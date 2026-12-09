# MailOps 產品定位、Engine 技術與 POC 邊界

標籤：`wayfinder:grilling`
狀態：closed（Round 4 使用者確認）
上層：[Wayfinder Map](../MAP.md)

## Question

MailOps Sidecar 是否採 Go 作為長期 Engine，或沿用團隊熟悉的 Node.js + TypeScript？如何讓它獨立於 Aigile 後端遷移、以版本化 API 整合，並選擇 POC 的執行模式、持久化、部署及最小 UI？

## Blocked by

無（語言與架構方向可決定；正式服務身份、資料政策及實際 API 仍待相關研究）

## Preliminary research

- [Microsoft Graph SDK 安裝](https://learn.microsoft.com/en-us/graph/sdks/sdk-installation)：Go 與 JavaScript 均有官方 SDK。
- [Go 使用者授權](https://learn.microsoft.com/en-us/graph/tutorials/go-authentication) 與 [Go app-only 授權](https://learn.microsoft.com/en-us/graph/tutorials/go-app-only)：官方支援兩種模式，但公司仍需核准應用及資料權限。
- [Graph 郵件 delta](https://learn.microsoft.com/en-us/graph/delta-query-messages)：各 folder 個別同步並持久保存游標。
- [Graph immutable ID](https://learn.microsoft.com/en-us/graph/outlook-immutable-id)：同信箱資料夾移動不改 ID，不保證跨信箱穩定。
- [Graph throttling](https://learn.microsoft.com/en-us/graph/throttling)：429 需依 Retry-After 退避。

## Preliminary recommendation (superseded in part)

Go modular service；POC 單一 process + durable SQLite（或已有維運能力時選 PostgreSQL），有界 workers、持久化 sync/checkpoint 與 outbox；不必引入 Redis/Kafka 或 Kubernetes。以經核准的 Graph delegated access 和乾跑模式開始，後續接 Aigile 現有 API 及限定身份。Go 與 Node 都可實現，不以語言取代可靠性設計。


## Resolution — Round 4

- 使用者確認 Go Engine、SQLite POC Database、Shadow Mode、獨立 Web UI（前輪選項為 React + Vite + TypeScript）。UI 不只是 Aigile 的測試附頁，而是可獨立使用的產品入口。完成 MailOps 功能與操作驗證之後才考慮 Aigile 接入；最後不接入也須可運作。
- 修正原先「Aigile 為卡片權威」候選：MailOps 自身須能管理案件、負責人、狀態、回覆歷程與結案，不依賴外部卡片平台。未來接入時才決定欄位權威與同步規則，不允許無規則的雙主寫入。
- POC 不寫正式 Aigile 卡、不自動寄信或修改 Outlook 郵件；以本地資料模擬實際操作、記錄自動派工候選及人工判斷。POC/MVP 主要資料為使用者現有 Outlook 的真實相關郵件；正式上線審批不阻塞開發交付，遵守現有權限與允許用途。Shadow 模式的操作結果不得被當成真實服務處理結果。
- API／外部整合預留為架構約束；不要求現階段完成 Aigile adapter 或任何特定第三方 API 寫入。
- 建議而非已確認：初期單一 Go process、Docker Compose、SQLite 持久化任務與 outbox、版本化 REST API；HTTP framework、SQL driver、資料庫遷移及 production topology 另於實作規格決定。
- 使用者的產品優先順序已確立，關閉本決策；分類規則、SLA、同步與驗收仍未定案。

## Live-first 修訂

優先完成實際 Graph → Go → SQLite → Codex/EDE → React 的端到端運作，不以完整 Mock provider、fixture infrastructure 或離線模擬器為 MVP 依賴。少量必要錯誤測試保留；正式副作用仍隔離。見 [Reality-first & Live-first 修訂](02-platform-and-policy.md#reality-first--live-first-修訂2026-12-08)。

## Round 15 部署決策交叉引用

[MailOps 獨立部署與上線條件](07-platform-selection.md) 已確認原生本機 Go 模組化單體、內嵌 React UI、SQLite durable jobs、獨立 monorepo 及版本化 REST；Docker 選配而非必要。此結論取代本票 Round 4 的初步部署建議，實際 driver/framework 選擇仍以 Live 實測決定。
