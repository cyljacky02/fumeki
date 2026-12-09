# 不自建 Entra App / Client ID 的 Outlook 郵件擷取研究

日期：2026-12-09。範圍：Fumeki 個人公司信箱的 local Live POC/MVP；不代表正式上線授權。對照 [v1.0 spec](https://github.com/cyljacky02/fumeki/issues/2)、[郵件入口 #3](https://github.com/cyljacky02/fumeki/issues/3)、[ADR 0005](../docs/adr/0005-graph-over-plain-net-http.md)、[ADR 0006](../docs/adr/0006-mailsync-and-evidence-layer-cut.md)、[既有可靠性研究](round14-email-reliability.md)。本檔僅記錄研究與候選方案，不變更既有決策。

## 結論

- 首選驗證：使用官方 Microsoft Graph PowerShell SDK 的預設應用程式，以 delegated Mail.Read 讀取既有公司信箱，不自建 App、不手動輸入 Client ID。若既有租戶政策允許，能以真實 Graph 測試歷史資料、Inbox/Sent Items、delta 等語意。
- 不自建 App 不等於無 App 身分或免授權。若 Fumeki 自己執行 OAuth，再用 Go net/http 直接呼叫 Graph，仍需要適用且經授權的註冊應用程式身分。可使用專為該用途提供的既有核准 App，或日後註冊；不可冒用別的 App 或從 Outlook/Explorer/SDK 擷取 token。
- 若目標僅為已登入 Classic Outlook 的 Windows 桌面 POC，OOM/COM 是不走 Graph 的原生本機方案；新版 Outlook 不支援 OOM/MAPI。此路徑不能算原規格的 Live Graph acceptance。
- 若公司已提供 Power Automate 的合規連線，Office 365 Outlook connector 可作雲端郵件入口；需要另確認歷史及寄件同步、交付本機方式、租戶 DLP、授權、完整性，並非現有 MailSync 等價替代。

## 官方文件事實與限制

| 方案 | 事實、限制 | 一手來源 |
| --- | --- | --- |
| Graph PowerShell | Connect-MgGraph 支援互動 delegated scopes，預設 Microsoft Graph PowerShell app registration；自訂 ClientId 為另一種選項。Invoke-MgGraphRequest 支援以 URI 呼叫 REST API，無須自己取得 bearer token。 | [Authentication commands](https://learn.microsoft.com/en-us/powershell/microsoftgraph/authentication-commands?view=graph-powershell-1.0), [Connect-MgGraph](https://learn.microsoft.com/en-us/powershell/module/microsoft.graph.authentication/connect-mggraph), [Invoke-MgGraphRequest](https://learn.microsoft.com/en-us/powershell/module/microsoft.graph.authentication/invoke-mggraphrequest) |
| OAuth | 自行實作 authorization code flow 必須帶已註冊 App 的 client_id。現有 Outlook 登入不授權任意第三方程式直接呼叫 Graph。 | [Get access on behalf of a user](https://learn.microsoft.com/en-us/graph/auth-v2-user) |
| 最小權限 | Mail.ReadBasic 不含正文、預覽、附件；Mail.Read delegated 可讀登入者的信箱，不要求該 permission 本身必須 admin consent，但租戶 consent policy 仍可能要求管理員批准。Microsoft 建議的 managed user consent policy 排除 Mail.Read 和 Mail.ReadBasic 等郵件權限。既有 Graph Explorer consent 不證明 PowerShell app consent。 | [Permissions reference](https://learn.microsoft.com/en-us/graph/permissions-reference), [Manage consent policies](https://learn.microsoft.com/en-us/entra/identity/enterprise-apps/manage-app-consent-policies), [Graph Explorer](https://learn.microsoft.com/en-us/graph/graph-explorer/graph-explorer-features) |
| MailSync | Folder message list 與 delta 可經官方 REST cmdlet 呼叫。delta 逐 folder，完整沿用 nextLink/deltaLink；使用 ImmutableId header、按現有規格對帳。 | [List messages](https://learn.microsoft.com/en-us/graph/api/user-list-messages?view=graph-rest-1.0), [Delta messages](https://learn.microsoft.com/en-us/graph/delta-query-messages), [Immutable identifiers](https://learn.microsoft.com/en-us/graph/outlook-immutable-id) |
| Classic Outlook OOM | 本機 COM automation 可存取 current profile 的資料夾，NewMailEx 只涵蓋 Outlook 運行時的新信，啟動補同步不會觸發；ItemAdd 大量新增可能漏事件。Object Model Guard/群組原則可能阻擋或要求提示，不應停用。 | [Automation](https://learn.microsoft.com/en-us/office/vba/outlook/concepts/getting-started/automating-outlook-from-a-visual-basic-application), [GetDefaultFolder](https://learn.microsoft.com/en-us/office/vba/api/outlook.namespace.getdefaultfolder), [NewMailEx](https://learn.microsoft.com/en-us/office/vba/api/outlook.application.newmailex), [ItemAdd](https://learn.microsoft.com/en-us/office/vba/api/outlook.items.itemadd), [Security behavior](https://learn.microsoft.com/en-us/office/vba/outlook/how-to/security/security-behavior-of-the-outlook-object-model) |
| 新 Outlook | 2026-09-23 官方功能比較仍列 OOM、COM add-ins、MAPI 不支援；Web add-ins 支援，但基本 ReadItem 只針對目前郵件；事件式 add-in 不是完整信箱常駐同步。 | [Feature comparison](https://support.microsoft.com/en-us/outlook/getstarted/feature-comparison-between-new-outlook-and-classic-outlook), [Add-in permissions](https://learn.microsoft.com/en-us/office/dev/add-ins/outlook/understanding-outlook-add-in-permissions), [Event-based activation](https://learn.microsoft.com/en-us/office/dev/add-ins/develop/event-based-activation) |
| Power Automate | Office 365 Outlook connector 有 When a new email arrives (V3) 與 shared mailbox V2；舊 webhook trigger 已 deprecated，現行 trigger 可跳過過大、受保護、無效內容郵件，不能當成完整觀測。雲端 flow 不能直接把 localhost 當成使用者的電腦；File System connector 可透過 on-premises gateway 存取本機/網路檔案。HTTP/premium、gateway、DLP、資料用途需確認。 | [Outlook connector](https://learn.microsoft.com/en-us/connectors/office365/), [File System connector](https://learn.microsoft.com/en-us/connectors/filesystem) |
| IMAP/POP | Exchange Online OAuth 仍要求已註冊的應用程式，並非自寫 Graph 的零 App 捷徑。 | [IMAP/POP/SMTP OAuth](https://learn.microsoft.com/en-us/exchange/client-developer/legacy-protocols/how-to-authenticate-an-imap-pop-smtp-application-by-using-oauth) |

## 最小可驗證 spike（經公司允許後由操作者本機執行）

如已安裝模組，不需重裝。以 normal delegated sign-in 登入，不使用帳密自動化、token 抄錄、第三方 app ID 或規避 MFA。先讀最少 metadata；正文和附件只讀核准且相關的樣本。不得將郵件、識別資訊或 delta URLs 寫入 Git/公開 logs。

```powershell
Install-Module Microsoft.Graph.Authentication -Scope CurrentUser
Connect-MgGraph -Scopes 'Mail.Read' -ContextScope Process
Get-MgContext | Select-Object Account, AuthType, Scopes
Invoke-MgGraphRequest -Method GET -Uri 'https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages?$top=5&$select=id,subject,receivedDateTime'
Disconnect-MgGraph
```

確認登入身份是預期的公司帳號、delegated 權限無非必要寫入/寄信 scope；若只需要 metadata 可先測 Mail.ReadBasic（仍可能需要 consent）。若 consent/MFA/Conditional Access/模組安裝政策拒絕，停止並記錄 BLOCKED，不改用別的 client 身分繞過。

## 對 Fumeki 的架構影響與候選選擇

Issue #2 R01/R02/R03 與 A01/A02/A05 要求實際 Graph、指定 Inbox/Sent/custom folders、bounded history、delta、case correlation、錯誤可見及唯讀。ADR 0005 要求 Go net/http、transport 強制 ImmutableId、read-only egress、可觀測 Retry-After 與 token-source seam；ADR 0006 將 checkpoint/coverage 保留在 MailSync。README 顯示 M1 尚待實作。Issue #3 記錄 Explorer 讀取成功（既有紀錄，非本次驗證）。

候選 A（先做）：官方 Graph PowerShell 作獨立 Graph 連通及 API 語意驗證，不改 Go 設計。若不能自建 App 且官方 SDK 通過，才評估 B。

候選 B：由持續運作、隔離的 PowerShell adapter 以官方 cmdlet 執行固定 GET allowlist，傳回資料/分頁連結/錯誤給 Go；Go 繼續管理 SQLite、MailSync checkpoints、Evidence、Case、Codex/EDE、SLA。不是 token broker；不將 SDK token 交給 Go。必須驗證 SDK 是否隱藏 429/retry、是否保留必要 response status/headers、ImmutableId 及 delta links、401/403/410 行為、跨程序復原、scope/account 驗證、任意命令/URI 注入防護、不可寫 Graph、授權撤銷。若無法滿足既有 guardrails，不接受為正式 adapter；若通過仍需 owner 更新 ADR/驗收定義。依賴 PowerShell runtime/module，不再是完全無依賴的 Go binary。

候選 C：使用合規的已註冊 Fumeki 專用/經批准適用 App + delegated OAuth，維持現有 Go transport；若正式產品需要獨立 Graph OAuth，仍是最乾淨的既定架構。公司是否會提供這樣的 App 尚未知。

候選 D：Classic Outlook COM 只作本機替代入口，先核對指定 Outlook store/account/folder，不讀其他信箱；poll + overlapping reconciliation 為主、事件為輔。Outlook 關閉或未同步時標明 coverage gap；COM EntryID 不可直接視為 Graph immutable ID；需另行驗證 headers/附件/回覆與 folder moves。不能宣告原本 Live Graph acceptance 通過。

候選 E：Power Automate 適合公司已提供 connector 的雲端模式；若使用既有核准的 SharePoint/OneDrive/本機 gateway 作交付，需保護 queue、去重、歷史與寄件回填、重試、漏件對帳、資料保留、DLP。新增 infrastructure 未獲 owner 決策，不建議 M1 先導入。

## 需要取得的實測證據

1. Graph PowerShell 是否在實際公司環境允許安裝、登入、同意 Mail.Read；記錄 PASS/BLOCKED，無 token 或郵件內容外流。
2. 核准的歷史相關郵件與新信、本人 Sent Items 及 reply headers；分頁、ImmutableId、folder delta、重新啟動與對帳。若僅 metadata 可用，不能算正文分類驗收通過。
3. SDK adapter 的 HTTP/安全邊界是否能滿足 ADR 0005；先做極小 spike，不新建通用 adapter 平台。
4. 若 A/B 被拒絕，向 IT 詢問已允許的 Graph 連線或核准的其他入口；不將 Classic COM/Power Automate/Graph Explorer 視為繞過拒絕的方式。
5. 真實郵件是否可以進入 Codex 是獨立資料用途授權，不因 Graph 讀取成功而自動成立。

本次為公開官方文件與既有 repo 設計的研究；未取得公司租戶設定、未登入 Outlook、未讀取實際郵件、未實測 PowerShell、未修改程式碼或架構決策。未提供獨立背景代理，直接完成研究。所有候選仍需依 spec 的 LIVE/TARGETED 標示及 owner 決策。
