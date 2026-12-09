# AI Runtime 與決策模型

標籤：`wayfinder:grilling`
狀態：closed（Round 6 已確認 Runtime 方向）
上層：[Wayfinder Map](../MAP.md)

## Question

如何在公司僅提供 Codex、未開放一般 LLM API 的現況，支援可替換的分類、抽取與決策能力？POC 採 CLI、ACP 或 App Server？何時值得引入專用決策模型？如何限制 agent 能力及避免郵件注入？

## Blocked by

- 無（Live POC/MVP 規劃可先進行）；正式產品身份及無人值守部署須經 [既有平台、授權與資安限制](02-platform-and-policy.md) 核准。

## Research notes — 2026-12-08

- [Codex non-interactive mode](https://learn.chatgpt.com/docs/non-interactive-mode)：`codex exec` 支援非互動、JSONL 事件、JSON Schema 最終結果、stdin、暫存 session 選項。已登入的 Codex 可供非互動執行；以組織許可、配額及產品條款為準。
- [Codex authentication](https://learn.chatgpt.com/docs/auth?surface=cli) 和 [access tokens](https://learn.chatgpt.com/docs/enterprise/access-tokens)：官方文件說明 ChatGPT 身份與 API key 的區別、受支援 workspace 的受控 automation token。不得抽取或轉售登入 token，或繞過公司限制；實際資格未確認。
- [Codex App Server](https://learn.chatgpt.com/docs/app-server)：長期執行的 JSON-RPC 雙向協定，適合深入客戶端整合。
- [codex-acp](https://github.com/agentclientprotocol/codex-acp)：ACP adapter 將請求轉成 Codex App Server 操作，提供 stdio、session 與事件；非必需 POC 依賴。
- [Gemini Decision 1](https://blog.google/innovation-and-ai/technology/developers-tools/gemini-decisions-api/)（2026-11-11）：專用 bounded decision 模型，yes/no、choice、rubric score、多模態；需另開通 API。
- [Microsoft-Decision-1.1](https://learn.microsoft.com/en-us/azure/foundry/foundry-models/how-to/use-foundry-models-microsoft-decision)：Foundry 專用分類、路由、排名及評分模型；官方有 support-ticket 例。需 Azure/Foundry 開通；M365 不等於有授權。
- [TypeSafe Jev API](https://api.typesafe.ai/redoc)：typed questions（yes/no、choice、score 等）；[jevi](https://jevlist.ai/projects/jevi) 是相關 CLI，而非模型本身（名稱對應為研究推定）。需服務端點與金鑰，不是離線模型。

## Proposed design (not yet approved)

Go core 定義 Extract/Decide 兩項能力與 Policy（規則式，非 AI）。Codex exec adapter 首先驗證結構化輸出；可實現兩種能力，但自報 confidence 不等同專用模型的概率，也不是校準後正確率。未來可新增 ACP/App Server、一般 LLM API、專用 decision API；避免多層 agent 及無條件雙模型呼叫。

安全：非互動、獨立 runner、最低權限、隔離無關檔案與秘密、不載入非核准 MCP/plugins/skills/hooks、不授予 Graph/SQLite/Aigile 操作權；郵件視作不可信資料，限制輸出 schema、候選 ID 和內容長度；逾時、限額、失敗時保存待審狀態，不直接排除郵件。只在批准的資料與身份範圍執行。CLI 本機執行不等同模型在本機推論。

## Round 6 frontier

- 是否先實作 Codex exec + JSON Schema，保留 ACP/App Server 為替代 adapter？
- 是否將 agent 輸出限定為候選及證據，由 Go 驗證後執行；人工審核是必要回退？
- 是否先實作 Codex runtime，再預留 LLM/Decision API 與最小必要 Mock 能力；等有核准的端點才做實際供應商 adapter？
- POC/MVP 優先使用現有可用 Codex 登入與真實個人信箱案例；正式身份及正式自動化由 IT 於上線前核准，現有資料用途限制仍適用。

## Resolution — Round 6

- Q22：Codex CLI first；預留 ACP / App Server adapter。
- Q23：GenerativeProvider 與 DecisionProvider 為獨立能力，POC 兩者可由 Codex 實現；不要求重複呼叫。
- Q24：第一版優先實測 Codex CLI；通用 LLM API adapter 契約保留，Mock 僅作必要輔助（非 MVP 前置）；專用 decision model adapters 非 MVP 依賴。
- Q25：Agent 僅分析並輸出結構化候選及證據，不直接操作郵件、工單、資料庫；由 Go Policy 驗證及執行。
- 現有 CLI 與 runner 隔離、配額及實際資料用途須驗證；正式非互動服務身份與用途審批為上線條件，見 [既有平台、授權與資安限制](02-platform-and-policy.md)。

## Live-first 修訂

不為尚未開放的 API 或 Mock adapter 花大量時間。優先用現有 Codex Runtime 真實執行結構化分類、規則生成及決策，保留原 Provider 契約。權限不足或資料不能送 AI 時，收錄流程可獨立運作並標示待審，不能以假模型結果充當 Live 驗收。見 [Reality-first & Live-first 修訂](02-platform-and-policy.md#reality-first--live-first-修訂2026-12-08)。
