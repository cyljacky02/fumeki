# TARGETED mock of the Classic Outlook object model for running the real
# read-only COM script under pwsh without Outlook. It is prepended to the
# script. The mailbox state is read from the JSON file in MAILOPS_MOCK_COM.
# Local times are returned with Kind=Unspecified, like COM.

$mock = Get-Content -Raw -LiteralPath $env:MAILOPS_MOCK_COM | ConvertFrom-Json

function MockTime([string]$s) {
  if ([string]::IsNullOrEmpty($s)) { return $null }
  return [DateTime]::SpecifyKind([DateTime]::Parse($s, [Globalization.CultureInfo]::InvariantCulture, [Globalization.DateTimeStyles]::AdjustToUniversal).ToLocalTime(), [DateTimeKind]::Unspecified)
}

class MockAccessor {
  [hashtable]$Props
  MockAccessor([hashtable]$p) { $this.Props = $p }
  [object] GetProperty([string]$uri) {
    if ($this.Props.ContainsKey($uri)) {
      $v = $this.Props[$uri]
      # Documented limitation: large binary properties cannot be read.
      if ($v -is [byte[]] -and $v.Length -gt 4088) { throw "out of memory" }
      return $v
    }
    throw "property not found"
  }
}

class MockAttachments {
  [System.Collections.ArrayList]$List
  [int]$Count = 0
  MockAttachments() { $this.List = New-Object System.Collections.ArrayList }
  [void] Add([object]$a) { [void]$this.List.Add($a); $this.Count = $this.List.Count }
  [object] Item([int]$i) { return $this.List[$i - 1] }
}

class MockItems : System.Collections.IEnumerable {
  [System.Collections.ArrayList]$List
  MockItems([System.Collections.ArrayList]$l) { $this.List = $l }
  [void] Sort([string]$prop, [bool]$desc) {
    $name = $prop.Trim('[', ']')
    $sorted = @($this.List | Sort-Object -Property $name -Descending:$desc)
    $this.List = New-Object System.Collections.ArrayList
    foreach ($x in $sorted) { [void]$this.List.Add($x) }
  }
  [System.Collections.IEnumerator] GetEnumerator() { return $this.List.GetEnumerator() }
}

class MockColumns {
  [System.Collections.ArrayList]$Names
  MockColumns() { $this.Names = New-Object System.Collections.ArrayList }
  [void] RemoveAll() { $this.Names.Clear() }
  [object] Add([string]$n) { [void]$this.Names.Add($n); return $n }
}

class MockRow {
  [object]$Source
  MockRow([object]$s) { $this.Source = $s }
  [object] Item([string]$name) { return $this.Source.$name }
}

function NewMockTable([System.Collections.ArrayList]$rows) {
  $t = [pscustomobject]@{ Rows = $rows; Index = 0; Columns = [MockColumns]::new() }
  $t | Add-Member -MemberType ScriptProperty -Name EndOfTable -Value { $this.Index -ge $this.Rows.Count }
  $t | Add-Member -MemberType ScriptMethod -Name GetNextRow -Value { $r = [MockRow]::new($this.Rows[$this.Index]); $this.Index++; return $r }
  return $t
}

$folders = @{}
$itemsByID = @{}
foreach ($f in $mock.folders) {
  $folders[$f.id] = [pscustomobject]@{ EntryID = $f.id; Name = $f.name; DefaultItemType = 0; Folders = @(); Raw = (New-Object System.Collections.ArrayList) }
}
foreach ($it in $mock.items) {
  $props = @{
    'http://schemas.microsoft.com/mapi/proptag/0x1035001F' = [string]$it.message_id
    'http://schemas.microsoft.com/mapi/proptag/0x5D01001F' = [string]$it.sender
    'http://schemas.microsoft.com/mapi/proptag/0x65E20102' = [byte[]][Text.Encoding]::ASCII.GetBytes([string]$it.change_key)
    'http://schemas.microsoft.com/mapi/proptag/0x0E070003' = $(if ($it.draft) { 8 } else { 1 })
  }
  $atts = [MockAttachments]::new()
  [int64]$totalSize = ([string]$it.body).Length
  foreach ($a in @($it.attachments)) {
    if ($null -eq $a) { continue }
    $bytes = [Convert]::FromBase64String([string]$a.data)
    $totalSize += $bytes.Length
    $ap = @{
      'http://schemas.microsoft.com/mapi/proptag/0x370E001F' = [string]$a.content_type
      'http://schemas.microsoft.com/mapi/proptag/0x37010102' = $bytes
    }
    if ($a.inline) { $ap['http://schemas.microsoft.com/mapi/proptag/0x3712001F'] = 'cid@x' }
    $att = [pscustomobject]@{ FileName = [string]$a.name; Size = $bytes.Length; Type = $(if ($a.embedded) { 5 } else { 1 }); PropertyAccessor = [MockAccessor]::new($ap); Data = $bytes }
    $att | Add-Member -MemberType ScriptMethod -Name SaveAsFile -Value { param($path) [IO.File]::WriteAllBytes($path, $this.Data) }
    $atts.Add($att)
  }
  $class = 43
  if ($it.class) { $class = [int]$it.class }
  $obj = [pscustomobject]@{
    EntryID              = [string]$it.id
    Class                = $class
    MessageClass         = $(if ($class -eq 43) { 'IPM.Note' } else { 'IPM.Appointment' })
    LastModificationTime = MockTime $it.modified
    CreationTime         = MockTime $(if ($it.created) { $it.created } else { $it.modified })
    ReceivedTime         = MockTime $it.received
    SentOn               = MockTime $it.sent
    Subject              = [string]$it.subject
    SenderEmailAddress   = [string]$it.sender
    SenderEmailType      = 'SMTP'
    Sent                 = -not [bool]$it.draft
    BodyFormat           = 2
    HTMLBody             = [string]$it.body
    Body                 = [string]$it.body
    Size                 = $totalSize
    Parent               = $folders[[string]$it.folder]
    Attachments          = $atts
    PropertyAccessor     = [MockAccessor]::new($props)
  }
  [void]$folders[[string]$it.folder].Raw.Add($obj)
  $itemsByID[[string]$it.id] = $obj
}
foreach ($f in $folders.Values) {
  $f | Add-Member -MemberType ScriptMethod -Name GetTable -Value { return NewMockTable $this.Raw }
  $f | Add-Member -MemberType ScriptProperty -Name Items -Value { return ,[MockItems]::new((New-Object System.Collections.ArrayList(, $this.Raw.ToArray()))) }
}
$store = [pscustomobject]@{ StoreID = [string]$mock.store_id; DisplayName = 'mock store' }
$store | Add-Member -MemberType ScriptMethod -Name GetDefaultFolder -Value { param($kind) if ($kind -eq 5 -and $folders.ContainsKey([string]$mock.sent_folder)) { return $folders[[string]$mock.sent_folder] }; throw 'could not find default folder' }.GetNewClosure()
$store | Add-Member -MemberType ScriptMethod -Name GetRootFolder -Value { [pscustomobject]@{ Folders = @($folders.Values) } }.GetNewClosure()
$ns = [pscustomobject]@{ ExchangeConnectionMode = [int]$mock.connection_mode; Offline = [bool]$mock.offline; Stores = @($store) }
$ns | Add-Member -MemberType ScriptMethod -Name GetStoreFromID -Value { param($id) if ($id -ne $store.StoreID) { throw 'could not find store' }; return $store }.GetNewClosure()
$ns | Add-Member -MemberType ScriptMethod -Name GetFolderFromID -Value { param($id, $sid) if (-not $folders.ContainsKey($id)) { throw 'could not find folder' }; return $folders[$id] }.GetNewClosure()
$ns | Add-Member -MemberType ScriptMethod -Name GetItemFromID -Value { param($id, $sid) if (-not $itemsByID.ContainsKey($id)) { throw 'The operation failed. could not find item' }; return $itemsByID[$id] }.GetNewClosure()
$global:MockOutlook = [pscustomobject]@{ Version = '16.0.mock' }
$global:MockOutlook | Add-Member -MemberType ScriptMethod -Name GetNamespace -Value { param($n) return $ns }.GetNewClosure()

function New-Object {
  param([Parameter(Position = 0)][string]$TypeName, [Parameter(Position = 1)][object[]]$ArgumentList, [string]$ComObject)
  if ($ComObject -eq 'Outlook.Application') { return $global:MockOutlook }
  if ($null -ne $ArgumentList) { return Microsoft.PowerShell.Utility\New-Object -TypeName $TypeName -ArgumentList $ArgumentList }
  return Microsoft.PowerShell.Utility\New-Object -TypeName $TypeName
}
