//go:build windows

package mailsync

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// Compile-time constant read-only Classic Outlook COM script. All request
// parameters arrive exclusively via UTF-8 JSON on stdin (zero argument
// interpolation). Never calls .Save(), never alters .UnRead, never sends mail.
const outlookCOMScript = `
$ErrorActionPreference = 'Stop'
$utf8 = New-Object System.Text.UTF8Encoding($false)
[Console]::InputEncoding = $utf8
[Console]::OutputEncoding = $utf8
$OutputEncoding = $utf8

function Emit($obj) {
  $json = $obj | ConvertTo-Json -Depth 6 -Compress
  [Console]::Out.Write($json)
}

function SafeMapiStr($item, [string]$uri) {
  try {
    $v = $item.PropertyAccessor.GetProperty($uri)
    if ($null -eq $v) { return '' }
    return [string]$v
  } catch { return '' }
}

function SafeUtc($dt) {
  if ($null -eq $dt) { return '' }
  try {
    $d = [DateTime]$dt
    if ($d.Year -lt 1980 -or $d.Year -ge 4000) { return '' }
    return $d.ToUniversalTime().ToString('o')
  } catch { return '' }
}

function SafeChangeKey($item) {
  try {
    $b = $item.PropertyAccessor.GetProperty('http://schemas.microsoft.com/mapi/proptag/0x65E20102')
    if ($null -ne $b -and $b.Length -gt 0) {
      return [BitConverter]::ToString([byte[]]$b).Replace('-', '')
    }
  } catch {}
  $mod = SafeUtc $item.LastModificationTime
  if ($mod -ne '') { return $mod }
  return [string]$item.EntryID
}

function SafeSender($item) {
  $smtp = SafeMapiStr $item 'http://schemas.microsoft.com/mapi/proptag/0x5D01001F'
  if ($smtp -ne '') { return $smtp }
  try {
    if ($item.SenderEmailType -eq 'EX' -and $null -ne $item.Sender) {
      $ex = $item.Sender.GetExchangeUser()
      if ($null -ne $ex -and -not [string]::IsNullOrWhiteSpace($ex.PrimarySmtpAddress)) {
        return [string]$ex.PrimarySmtpAddress
      }
    }
  } catch {}
  try { return [string]$item.SenderEmailAddress } catch { return '' }
}

function SafeIsDraft($item) {
  try {
    $flags = [int]$item.PropertyAccessor.GetProperty('http://schemas.microsoft.com/mapi/proptag/0x0E070003')
    if (($flags -band 8) -ne 0) { return $true }
  } catch {}
  try { return (-not [bool]$item.Sent) } catch { return $false }
}

function SafeInt([scriptblock]$f) {
  try { return [int](& $f) } catch { return -1 }
}

function SafeBool([scriptblock]$f) {
  try { return [bool](& $f) } catch { return $false }
}

function InWindow([string]$s, [DateTime]$startUtc, [DateTime]$endUtc) {
  if ($s -eq '') { return $false }
  $t = [DateTime]::Parse($s).ToUniversalTime()
  return ($t -ge $startUtc -and $t -le $endUtc)
}

function HasAttachments($item) {
  try { return ([int]$item.Attachments.Count -gt 0) } catch { return $false }
}

function MessageJson($m, [string]$recStr, [string]$sentStr) {
  return [pscustomobject]@{
    id                  = [string]$m.EntryID
    change_key          = SafeChangeKey $m
    subject             = [string]$m.Subject
    sender              = SafeSender $m
    internet_message_id = SafeMapiStr $m 'http://schemas.microsoft.com/mapi/proptag/0x1035001F'
    in_reply_to         = SafeMapiStr $m 'http://schemas.microsoft.com/mapi/proptag/0x1042001F'
    references          = SafeMapiStr $m 'http://schemas.microsoft.com/mapi/proptag/0x1039001F'
    transport_headers   = SafeMapiStr $m 'http://schemas.microsoft.com/mapi/proptag/0x007D001F'
    sent_at             = $sentStr
    received_at         = $recStr
    is_draft            = SafeIsDraft $m
    has_attachments     = HasAttachments $m
  }
}

function AttachmentList($item) {
  $list = New-Object System.Collections.ArrayList
  try {
    for ($i = 1; $i -le $item.Attachments.Count; $i++) {
      $a = $item.Attachments.Item($i)
      $mime = SafeMapiStr $a 'http://schemas.microsoft.com/mapi/proptag/0x370E001F'
      $cid = SafeMapiStr $a 'http://schemas.microsoft.com/mapi/proptag/0x3712001F'
      $name = ''
      try { $name = [string]$a.FileName } catch { try { $name = [string]$a.DisplayName } catch {} }
      [void]$list.Add([pscustomobject]@{
        index        = $i
        name         = $name
        content_type = $mime
        size         = [int64]$a.Size
        is_inline    = ($cid -ne '')
      })
    }
  } catch {}
  return $list
}

try {
  $raw = [Console]::In.ReadToEnd()
  $req = $raw | ConvertFrom-Json
  $outlook = New-Object -ComObject Outlook.Application
  $ns = $outlook.GetNamespace('MAPI')

  switch ([string]$req.op) {
    'stores' {
      $list = New-Object System.Collections.ArrayList
      foreach ($st in $ns.Stores) {
        [void]$list.Add([pscustomobject]@{
          store_id     = [string]$st.StoreID
          display_name = [string]$st.DisplayName
        })
      }
      Emit ([pscustomobject]@{ ok = $true; stores = @($list) })
    }
    'status' {
      $st = $ns.GetStoreFromID([string]$req.store_id)
      Emit ([pscustomobject]@{
        ok              = $true
        store_id        = [string]$st.StoreID
        store_name      = [string]$st.DisplayName
        outlook_version = [string]$outlook.Version
        connection_mode = SafeInt { $ns.ExchangeConnectionMode }
        offline         = SafeBool { $ns.Offline }
      })
    }
    'folders' {
      $st = $ns.GetStoreFromID([string]$req.store_id)
      $out = New-Object System.Collections.ArrayList
      $queue = New-Object System.Collections.Queue
      foreach ($child in $st.GetRootFolder().Folders) {
        $queue.Enqueue(@($child, '', ''))
      }
      while ($queue.Count -gt 0 -and $out.Count -lt 300) {
        $pair = $queue.Dequeue()
        $f = $pair[0]
        $parentId = $pair[1]
        $prefix = $pair[2]
        $name = [string]$f.Name
        if ($prefix -ne '') { $fullName = "$prefix/$name" } else { $fullName = $name }
        $isMail = $false
        try { $isMail = ([int]$f.DefaultItemType -eq 0) } catch {}
        if ($isMail) {
          [void]$out.Add([pscustomobject]@{
            id        = [string]$f.EntryID
            name      = $fullName
            parent_id = $parentId
          })
          foreach ($sub in $f.Folders) {
            $queue.Enqueue(@($sub, [string]$f.EntryID, $fullName))
          }
        }
      }
      Emit ([pscustomobject]@{ ok = $true; folders = @($out) })
    }
    'sync' {
      # Stable watermark paging (P1): resume strictly after the committed
      # (LastModificationTime, EntryID) watermark in ascending order, so an
      # item modified or inserted mid-round moves after the watermark instead
      # of shifting offsets and being skipped.
      $folder = $ns.GetFolderFromID([string]$req.folder_id, [string]$req.store_id)
      $startUtc = [DateTime]::Parse([string]$req.start).ToUniversalTime()
      $endUtc = [DateTime]::MaxValue
      if ([string]$req.end -ne '') { $endUtc = [DateTime]::Parse([string]$req.end).ToUniversalTime() }
      $afterMod = [DateTime]::Parse([string]$req.after_mod).ToUniversalTime()
      $afterKey = $afterMod.ToString('yyyyMMddHHmmssfffffff') + '|' + [string]$req.after_id
      $limit = [int]$req.limit
      if ($limit -le 0 -or $limit -gt 100) { $limit = 50 }
      $items = $folder.Items
      $items.Sort('[LastModificationTime]', $true)
      $keys = New-Object 'System.Collections.Generic.List[string]'
      $byKey = @{}
      foreach ($m in $items) {
        $modStr = SafeUtc $m.LastModificationTime
        if ($modStr -eq '') { continue }
        $mod = [DateTime]::Parse($modStr).ToUniversalTime()
        if ($mod -lt $afterMod) { break }
        $key = $mod.ToString('yyyyMMddHHmmssfffffff') + '|' + [string]$m.EntryID
        if ([string]::CompareOrdinal($key, $afterKey) -le 0) { continue }
        [void]$keys.Add($key)
        $byKey[$key] = @($m, $mod)
      }
      $keys.Sort([StringComparer]::Ordinal)
      $msgs = New-Object System.Collections.ArrayList
      $nextMod = $afterMod
      $nextId = [string]$req.after_id
      $hasMore = $false
      for ($i = 0; $i -lt $keys.Count; $i++) {
        if ($msgs.Count -ge $limit) { $hasMore = $true; break }
        $pair = $byKey[$keys[$i]]
        $m = $pair[0]
        $nextMod = $pair[1]
        $nextId = [string]$m.EntryID
        $cls = 0
        try { $cls = [int]$m.Class } catch {}
        if ($cls -ne 43) { continue }
        $recStr = SafeUtc $m.ReceivedTime
        $sentStr = SafeUtc $m.SentOn
        if (-not (InWindow $recStr $startUtc $endUtc) -and -not (InWindow $sentStr $startUtc $endUtc)) { continue }
        [void]$msgs.Add((MessageJson $m $recStr $sentStr))
      }
      Emit ([pscustomobject]@{
        ok       = $true
        messages = @($msgs)
        has_more = $hasMore
        next_mod = $nextMod.ToString('o')
        next_id  = $nextId
      })
    }
    'ids' {
      # Independent reconciliation path (A02): the Table object keyed on
      # ReceivedTime/SentOn, never the LastModificationTime scan.
      $folder = $ns.GetFolderFromID([string]$req.folder_id, [string]$req.store_id)
      $startUtc = [DateTime]::Parse([string]$req.start).ToUniversalTime()
      $endUtc = [DateTime]::Parse([string]$req.end).ToUniversalTime()
      $table = $folder.GetTable()
      $table.Columns.RemoveAll()
      [void]$table.Columns.Add('EntryID')
      [void]$table.Columns.Add('MessageClass')
      [void]$table.Columns.Add('ReceivedTime')
      [void]$table.Columns.Add('SentOn')
      $refs = New-Object System.Collections.ArrayList
      $overflow = $false
      while (-not $table.EndOfTable) {
        $row = $table.GetNextRow()
        $cls = [string]$row.Item('MessageClass')
        if (-not $cls.StartsWith('IPM.Note', [StringComparison]::OrdinalIgnoreCase)) { continue }
        $recStr = SafeUtc $row.Item('ReceivedTime')
        $sentStr = SafeUtc $row.Item('SentOn')
        if (-not (InWindow $recStr $startUtc $endUtc) -and -not (InWindow $sentStr $startUtc $endUtc)) { continue }
        if ($refs.Count -ge 40000) { $overflow = $true; break }
        [void]$refs.Add([pscustomobject]@{ id = [string]$row.Item('EntryID'); received_at = $recStr; sent_at = $sentStr })
      }
      if ($overflow) {
        Emit ([pscustomobject]@{ ok = $false; error_kind = 'invalid_response'; detail = 'folder window exceeds the reconciliation enumeration limit' })
        break
      }
      Emit ([pscustomobject]@{ ok = $true; refs = @($refs) })
    }
    'item' {
      $m = $ns.GetItemFromID([string]$req.item_id, [string]$req.store_id)
      $parentId = ''
      try { $parentId = [string]$m.Parent.EntryID } catch {}
      $msg = MessageJson $m (SafeUtc $m.ReceivedTime) (SafeUtc $m.SentOn)
      $msg | Add-Member -NotePropertyName folder_id -NotePropertyValue $parentId
      Emit ([pscustomobject]@{ ok = $true; messages = @($msg) })
    }
    'attachment' {
      $item = $ns.GetItemFromID([string]$req.item_id, [string]$req.store_id)
      $parentId = ''
      try { $parentId = [string]$item.Parent.EntryID } catch {}
      if ($parentId -ne [string]$req.folder_id) {
        Emit ([pscustomobject]@{ ok = $false; error_kind = 'not_found'; detail = 'item moved out of folder' })
        break
      }
      $index = [int]$req.attachment_index
      if ($index -lt 1 -or $index -gt $item.Attachments.Count) {
        Emit ([pscustomobject]@{ ok = $false; error_kind = 'not_found'; detail = 'attachment not found' })
        break
      }
      $att = $item.Attachments.Item($index)
      if ([int]$att.Type -ne 1) {
        Emit ([pscustomobject]@{ ok = $false; error_kind = 'invalid_response'; detail = 'only file attachments can be read' })
        break
      }
      if ([int64]$att.Size -gt [int64]$req.limit) {
        Emit ([pscustomobject]@{ ok = $false; error_kind = 'too_large'; detail = 'attachment exceeds the size limit' })
        break
      }
      # Read PR_ATTACH_DATA_BIN in memory; never SaveAsFile to disk.
      $bytes = [byte[]]$att.PropertyAccessor.GetProperty('http://schemas.microsoft.com/mapi/proptag/0x37010102')
      if ($bytes.Length -gt [int64]$req.limit) {
        Emit ([pscustomobject]@{ ok = $false; error_kind = 'too_large'; detail = 'attachment exceeds the size limit' })
        break
      }
      Emit ([pscustomobject]@{ ok = $true; content = [Convert]::ToBase64String($bytes) })
    }
    'body' {
      $item = $ns.GetItemFromID([string]$req.item_id, [string]$req.store_id)
      $parentId = ''
      try { $parentId = [string]$item.Parent.EntryID } catch {}
      if ($parentId -ne [string]$req.folder_id) {
        Emit ([pscustomobject]@{ ok = $false; error_kind = 'not_found'; detail = 'item moved out of folder' })
        break
      }
      $ctype = 'text'
      $content = ''
      try {
        if ([int]$item.BodyFormat -eq 2 -and -not [string]::IsNullOrEmpty([string]$item.HTMLBody)) {
          $ctype = 'html'
          $content = [string]$item.HTMLBody
        } else {
          $content = [string]$item.Body
        }
      } catch {
        $content = [string]$item.Body
      }
      Emit ([pscustomobject]@{
        ok                = $true
        id                = [string]$item.EntryID
        folder_id         = $parentId
        change_key        = SafeChangeKey $item
        content_type      = $ctype
        content           = $content
        in_reply_to       = SafeMapiStr $item 'http://schemas.microsoft.com/mapi/proptag/0x1042001F'
        references        = SafeMapiStr $item 'http://schemas.microsoft.com/mapi/proptag/0x1039001F'
        transport_headers = SafeMapiStr $item 'http://schemas.microsoft.com/mapi/proptag/0x007D001F'
        attachments       = @(AttachmentList $item)
      })
    }
    default {
      Emit ([pscustomobject]@{ ok = $false; error_kind = 'invalid_response'; detail = 'unsupported operation' })
    }
  }
} catch {
  $msg = $_.Exception.Message
  $kind = 'unavailable'
  if ($msg -match 'Access is denied|0x80070005|0x80004004') {
    $kind = 'permission_denied'
  } elseif ($msg -match 'could not find|0x8004010F') {
    $kind = 'not_found'
  }
  Emit ([pscustomobject]@{
    ok         = $false
    error_kind = $kind
    detail     = 'Classic Outlook COM call failed; ensure Classic Outlook is open and signed in'
  })
}
`

var encodedOutlookScript = encodeUTF16LEBase64(outlookCOMScript)

func encodeUTF16LEBase64(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		binary.LittleEndian.PutUint16(b[i*2:], v)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func runOutlookCOM(ctx context.Context, req outlookRequest) ([]byte, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, &Failure{Kind: FailureInvalid}
	}
	psPath := findWindowsPowerShell()
	if psPath == "" {
		return nil, &Failure{Kind: FailureUnavailable, Detail: "Windows PowerShell (powershell.exe) not found"}
	}
	callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(callCtx, psPath, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodedOutlookScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
	cmd.Stdin = bytes.NewReader(payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return nil, &Failure{Kind: FailureUnavailable, Detail: "Classic Outlook COM timed out; check whether Classic Outlook is open and responsive"}
		}
		// If the script emitted a structured JSON failure before exiting, prefer that.
		if trimmed := bytes.TrimSpace(stdout.Bytes()); len(trimmed) > 0 && trimmed[0] == '{' {
			return trimmed, nil
		}
		return nil, &Failure{Kind: FailureUnavailable, Detail: "Classic Outlook COM unavailable; ensure Classic Outlook is open and signed in"}
	}
	out := bytes.TrimSpace(stdout.Bytes())
	if len(out) == 0 || len(out) > maxGraphResponse {
		return nil, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned an empty or oversized response"}
	}
	return out, nil
}

func findWindowsPowerShell() string {
	if sysDir, err := windows.GetSystemDirectory(); err == nil && sysDir != "" {
		candidate := filepath.Join(sysDir, "WindowsPowerShell", "v1.0", "powershell.exe")
		if p, err := exec.LookPath(candidate); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("powershell.exe"); err == nil && strings.EqualFold(filepath.Ext(p), ".exe") {
		return p
	}
	return ""
}
