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
    'messages' {
      $folder = $ns.GetFolderFromID([string]$req.folder_id, [string]$req.store_id)
      $startUtc = [DateTime]::Parse([string]$req.start).ToUniversalTime()
      $endUtc = [DateTime]::Parse([string]$req.end).ToUniversalTime()
      $cutoffMod = $startUtc.AddDays(-2)
      $offset = [int]$req.offset
      $limit = [int]$req.limit
      if ($limit -le 0 -or $limit -gt 100) { $limit = 50 }
      $items = $folder.Items
      $items.Sort('[LastModificationTime]', $true)
      $matched = 0
      $hasMore = $false
      $msgs = New-Object System.Collections.ArrayList
      foreach ($m in $items) {
        $modUtcStr = SafeUtc $m.LastModificationTime
        if ($modUtcStr -ne '') {
          $modUtc = [DateTime]::Parse($modUtcStr).ToUniversalTime()
          if ($modUtc -lt $cutoffMod) { break }
        }
        $cls = 0
        try { $cls = [int]$m.Class } catch {}
        if ($cls -ne 43) { continue }
        $recStr = SafeUtc $m.ReceivedTime
        $sentStr = SafeUtc $m.SentOn
        $inWin = $false
        if ($recStr -ne '') {
          $rt = [DateTime]::Parse($recStr).ToUniversalTime()
          if ($rt -ge $startUtc -and $rt -le $endUtc) { $inWin = $true }
        }
        if (-not $inWin -and $sentStr -ne '') {
          $st2 = [DateTime]::Parse($sentStr).ToUniversalTime()
          if ($st2 -ge $startUtc -and $st2 -le $endUtc) { $inWin = $true }
        }
        if (-not $inWin) { continue }
        if ($matched -lt $offset) {
          $matched++
          continue
        }
        if ($msgs.Count -ge $limit) {
          $hasMore = $true
          break
        }
        $matched++
        [void]$msgs.Add([pscustomobject]@{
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
        })
      }
      Emit ([pscustomobject]@{
        ok          = $true
        messages    = @($msgs)
        has_more    = $hasMore
        next_offset = ($offset + $msgs.Count)
      })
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
