# 既有平台、授權與資安限制

標籤：`wayfinder:research`
狀態：closed（Round 13 使用者確認條件式架構；公司實際授權及實測未取得）
上層：[Wayfinder Map](../MAP.md)

## Question

查明公司實際已採用的 ITSM（例如 ServiceNow、JSM）、Microsoft 365 / Exchange 架構、Power Platform 授權、Graph 權限、資料分類及 AI 使用政策。只使用經授權的來源，不讀取未授權客訴資料。哪些工具能在現有規範內運作？

## Blocked by

無（可開始）

## Round 2 更新

- M365、Power Platform、自建皆可作為候選；使用者已確認獨立自建 MailOps 優先，Aigile 未來選配。
- 需確認 POC 的 delegated Mail.Read 應用授權、可處理的郵件與附件範圍、公司核准的 LLM 與留存規則；不以 Graph Explorer 的成功推定正式授權。
- 正式信箱、DL 成員資格、限定範圍 mail flow rule 和 app-only / Exchange RBAC 仍是 Production gate。


Round 4：POC 採 Shadow Mode；正式信箱與正式派工授權是上線 gate。原先合成資料優先的提案已由下方 Reality-first & Live-first 修訂取代。

## Round 5 更新

使用者確認公司目前僅支援 Codex，未開放 LLM API endpoint。Codex CLI、ACP 或 App Server 技術可用不等於公司核准將客訴資料送入模型或允許無人值守執行。確認 workspace、資料分類、保留規則、自動化身份、限額、部署位置與權限；POC/MVP 優先使用現有可合法操作的 Codex 與個人信箱，正式用途及服務身份另於上線前確認。任何其他 decision model 的 API 需要獨立審批。

## Round 13 Research — 2026-12-08

已完成公開技術文件查核，結果及來源見 [Round 13 平台與資安研究](../research/round13-platform-and-policy.md)。未取得公司正式政策及租戶授權；研究結論包含上述證據缺口，不視為公司已核准。

## Resolution — Round 13 使用者確認（2026-12-08）

使用者逐項確認 Q62–Q68 如下，無其他補充或變更。以下為本票正式的條件式規劃決策：

- Q62 `delegated-readonly`：經核准的 single-tenant app 與個人信箱 delegated Mail.Read；不申請 Mail.ReadWrite / Mail.Send / Mail.Read.Shared。以現有帳號權限及允許用途為邊界，優先實際讀取個人信箱相關郵件；不得繞過 consent/Conditional Access。Mail.Read 不提供 folder-level scope；應限制應用讀取與處理範圍，不能聲稱此為 Entra 強制隔離。
- Q63 `scoped-app-only`：正式採專用追蹤信箱、IT 核准的 Exchange Application RBAC scoped Application Mail.Read；移除未限定的等效 Entra grant，驗證 scope 內可讀、scope 外拒絕；實際信箱型別與容量/合規授權另核准。
- Q64 `bounded-observation`：保留個人 Outlook + CC 部門 DL 流程，正式追蹤信箱加入 DL 為候選；狹義 mail flow rules 及歷史回填分開核准，預設新信開始、附件按需。不讀其他同仁個人信箱、不將未觀測當未回覆。
- Q65 `approved-codex-runtime`：Codex CLI first 保持不變；經核准的 workspace/身份/用途/runner/配額與資料分類才可運作，無人值守須專門核准；若支援官方 workspace access token，由管理方許可後使用，不抽取或共享個人登入 token，不當一般 API proxy。Mock 僅供必要故障測試；若特定真實輸入不允許交付 AI，則保留待分析或人工審核，本機 CLI 不等於本地模型，ephemeral 不等於零留存。
- Q66 `data-minimization`：以核准來源/用途/資料類型/保存/環境為授權邊界；只傳送必要內容，附件預設不送 AI；資料分類與去識別由資料 Owner 核准，日誌/匯出避免正文/附件/secret；本地資料、模型輸入輸出、標註集、備份都受保存及刪除政策。憑證與 AI runner 隔離，不把正式上線審批當作現有權限內真實資料驗證的前置條件，也不將現有讀信權視為任意 AI 傳輸許可。
- Q67 `optional-platforms`：Power Platform / ITSM / Aigile 不為獨立 MVP 依賴；只有確認授權及 DLP 後才接選配通知/整合。不推定公司採用特定 ITSM 或有 premium connector。
- Q68 `approval-gated`：把平台能力研究、設計決策、實際公司核准及技術驗證分開；正式公司上線審批為 Production gate；POC/MVP 以現有個人 Outlook、真實郵件及現有可用 Codex 為主。若既有權限或政策不允許某操作，該操作 fail closed，其他開發不被全面阻塞。未取得的正式核准不寫成已取得授權。

確認 Q62–68 僅代表設計選擇，不能代替 IT/資安/資料 Owner 的授權。不在本輪修改正式租戶、信箱、DL、規則、帳號或 API。


### 結案邊界及後續依賴

- 本票結案僅解除後續規劃阻擋，不代表完成公司授權、Graph/Codex 實測或正式驗收。未取得的核准證據及責任角色見[研究清單](../research/round13-platform-and-policy.md#待公司核准的證據清單)。
- [郵件同步可靠性與關聯策略](05-email-reliability.md) 可開始公開文件研究與以個人信箱為主的 Live 測試設計；現有操作權限仍須遵守。
- [MailOps 獨立部署與上線條件](07-platform-selection.md) 與 [驗收標準與 MVP 範圍](08-acceptance.md) 必須繼承分階段核准、最小權限、資料治理及正式操作 fail-closed 條件。

## Reality-first & Live-first 修訂（2026-12-08）

使用者追加明確確認（取代 Round 13 及歷史票中「先以合成資料／Mock 為主，正式真實資料核准才開始 POC/MVP」的推論）：

- 正式公司 IT、資安、Codex 與資料治理的產品上線核准，安排於 Production 前完成；不作為 POC 或 MVP 開發與交付的前置依賴。
- POC 與 MVP 必須以使用者自己的現有公司 Outlook 及其中真實相關郵件為主，包含相關歷史信及持續同步的新信；Graph 與現有 Codex Runtime 優先實際串接與驗證。不得擴張到其他同仁的信箱，不自行調整租戶或正式流程。
- Shadow Mode 隔離對外及正式業務副作用，不代表合成資料模式。真實證據、分類、案例、責任候選、SLA、EDE 與 Dashboard 應在 MailOps 內真實運作；不改 Outlook、不自動外寄、不寫外部正式卡片。
- 現有權限和允許的資料用途不是新一輪正式上線審批；若 Graph consent、資料用途或 Codex 權限實際不允許某操作，不繞過、不擷取憑證、不傳送不允許的資料，該操作保留待處理／人工審核並記錄真實阻礙；不能以 Mock 假稱 Live 驗收完成。
- Offline fixtures、Mock Data、完整模擬器與大規模自建假資料集不是 POC/MVP 主線。保留少量有價值的故障注入、邊界測試與必要替代 provider 能力；公開真實資料集若能快速取得、使用條款適用且具有代表性，可作選配預檢，見[公開資料集候選](../research/live-data-datasets.md)。不為此延遲 Live 驗證。
- Q62–Q68 的唯讀、限定觀測、Codex CLI First、資料最小化、獨立產品與正式授權設計維持；Q68 的適用時點依本修訂明確限於正式上線審批。Q55–Q61 的品質安全條件維持，正式自動化門檻不成為 POC/MVP 基礎功能交付的前置。

此修訂由使用者明示，不另開新票；本票保持 closed，後續依賴不新增。公司實際授權與技術可用性仍未查證。
