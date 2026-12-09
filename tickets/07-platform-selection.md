# MailOps 獨立部署與上線條件

標籤：`wayfinder:grilling`
狀態：closed（Round 15 使用者確認 Q77–Q85；規劃結案，Live 實測待執行）
上層：[Wayfinder Map](../MAP.md)

## Question

在獨立 MailOps 產品方向已確認之下，確立 POC 與正式環境的部署模式、資料庫與備份、身份與角色、營運交接、啟用實際派工的門檻及回退方式。Microsoft 365 原生能力可作輔助，不再以 Aigile 或 ITSM 接入作為交付前提。

## Blocked by

- [既有平台、授權與資安限制](02-platform-and-policy.md)
- [郵件同步可靠性與關聯策略](05-email-reliability.md)
- [系統分類與派工規則](04-routing-policy.md)
- [SLA、提醒與管理指標](06-sla-and-insights.md)
- [Dashboard 指標、操作權限與稽核](16-dashboard-and-governance.md)
- [MailOps 產品定位、Engine 技術與 POC 邊界](10-engine-stack.md)
- [分類品質與自動化門檻](12-ai-evaluation.md)（正式自動派工啟用條件須依已確認的品質門檻）

## Scope update — Round 4

Go、SQLite、Shadow Mode、獨立 Web UI 已確認；Aigile 整合是未來的選配，不是本決策的阻塞項目。正式環境的部署方案及資料政策尚未驗證。

## Round 11 update

Dashboard 治理方向已確認，見 [Dashboard 指標、操作權限與稽核](16-dashboard-and-governance.md)。部署決策需將邏輯角色及資料範圍映射至核准身份、正文／附件及匯出權限、核准與稽核保存政策，並明確隔離 Shadow 與正式副作用。正式 SLA 數值、工作日曆、通知管道、保存期限及安全審批尚待定。此處不以邏輯角色設計替代公司正式授權。

## Round 12 update

[分類品質與自動化門檻](12-ai-evaluation.md) 已完成設計決策。部署須區分 Live POC、Live MVP、正式人工作業輔助及受控自動化，並依系統／操作範圍驗證品質、授權、回退與稽核條件；未經驗證不得啟用正式自動操作。原提案的數字是規劃目標，並非已通過正式驗收。真實資料授權、runtime 可用性及同步實測仍須驗證。


## Round 13 update

依 [既有平台、授權與資安限制](02-platform-and-policy.md) 的條件式結論設計獨立部署。須具備分離的 Live Graph/Codex Shadow、Live MVP、正式輔助與受控自動化操作邊界；未授權的 provider、郵件來源及正式副作用不得啟用。規劃需涵蓋 delegated POC、scoped app-only 正式信箱、憑證與 AI runner 隔離、資料保存及銷毀、核准身份與權限正反測試。正式公司審批是 Production 上線閘門，不作為現有權限內 Live POC/MVP 開發交付前置；詳細證據及責任角色見[研究清單](../research/round13-platform-and-policy.md)。仍待同步可靠性決策完成後進行本票。

## Live-first 修訂（Round 15 輸入）

優先考慮可在現有個人使用環境實際執行的 Go/SQLite/React/Codex 組合、持久化資料及 Live 同步。正式服務身份、專用信箱、中央部署、SSO/企業角色映射與公司審批留到 Production；保留產品內基本權限隔離、資料最小化、備份及稽核設計，不能以模擬器替代 Live MVP。現有權限不足僅標示該功能的真實阻礙。具體部署方式仍由本票決定，見 [Reality-first & Live-first 修訂](02-platform-and-policy.md#reality-first--live-first-修訂2026-12-08)。

## Round 14 update — 可開始

[郵件同步可靠性與關聯策略](05-email-reliability.md) 已結案，所有前置規劃票均已完成。Round 15 需決定具體部署及模組契約，繼承已確認的 Live-first 同步架構：Go/SQLite 持久化 per-folder checkpoint、單 writer、頁面資料/待處理工作/checkpoint 原子交易、分層識別、可冪等重播、收錄與 Codex 分離、故障復原與 ID 對帳；必要正文待補抓不標示 Evidence Ready。備份/恢復須涵蓋資料、工作及 checkpoint 一致性。初期不以 webhook、Redis 或外部 queue 為必要依賴；現有個人環境及實際郵件為 Live POC/MVP 優先，正式中央部署、企業身份、專用信箱及公司上線審批為 Production 獨立條件。實際 deployment 選擇及技術驗證仍待本票決定。

## Resolution — Round 15（Reality-first & Live-first）

使用者於 2026-12-09 回覆「ALL YES, AS RECOMMENDED」，確認 Q77–Q85 全部推薦方案。本輪僅處理獨立部署與上線條件；下列為已確認的設計決策，尚未實作或實測。候選名稱、預設值及須實測的選型仍按原提案保留。沿用現有個人公司 Outlook 的真實相關歷史及新信、現有 Codex、Go/SQLite/React、EDE、Shadow 隔離與現有權限內使用。正式企業部署審批留至 Production；不以 Mock 或公開資料集替代 Live POC/MVP。

- **Q77 `native-local-first` — Local-first 部署。** Go modular monolith 單一主程序提供同源 HTTP API、背景 workers、內嵌 React/Vite/TypeScript build 靜態資源；開發時可各自啟動 Vite/Go。Codex CLI 為隔離子程序，非內嵌模型。原生本機啟動優先；Docker 選配，不依賴 Redis/Kafka/Kubernetes、公開 webhook、中央主機或 Aigile。實際 OS、CLI、Go/Node 工具鏈在第一條 Live 路徑驗證；不得承諾所有平台已支援。
- **Q78 `modular-monorepo` — 獨立 repo 與模組契約。** 候選目錄 cmd/mailops、internal/{mailsync,evidence,cases,registry,decision,evaluation,sla,governance,jobs,storage,web}、ui、migrations、docs、scripts；依能力分組，實作可合併，不強制每個資料夾、每張表各有 interface。MailSync 封裝分頁、delta、對帳、checkpoint；Case 模組維持案件不變量；Go Policy 驗證 AI/EDE 建議；storage 集中交易，HTTP 僅透過業務介面。版本化 REST /api/v1，Aigile 未來用 adapter 而非共享 DB。首版優先標準 Go net/http、database/sql 或同等薄層；不先造 framework，工具庫選擇以 Live spike 決定。
- **Q79 `durable-sqlite` — SQLite 與 schema。** 同一本機持久化 DB 支援 Mail Sources、Mailbox Item/Logical Email/證據、同步基線/checkpoints/gaps、Cases/Links/Events、Registry、Decisions、Verified Annotation/Dataset/Benchmark、EDE 版本、SLA、Roles/Scopes/Audit、Jobs。資料群組不是硬性 table 名稱。WAL、本機磁碟、短交易、foreign keys（每連線啟用）、unique/idempotency keys、版本化 migration；序列化寫入，不把 AI 網路呼叫放在交易中；repo 與資料目錄隔離，不提交真實郵件/秘密。具體 driver 和 schema 於實作驗證決定。
- **Q80 `durable-workers` — 持久化 jobs。** Round 14 原子頁面交易同時保存收錄/待辦/checkpoint。獨立 sync、content fetch、analysis、SLA、evaluation/規則 replay 工作；SQLite job 狀態 queued/running/retry_wait/succeeded/needs_attention（名稱候選），租約及過期回收、attempt/backoff、限流與人工重試。初始每個 folder 單一同步 writer、Codex concurrency=1（可配置），規則能回答的欄位不重複呼叫模型。可能重跑外部推論，不宣稱 exactly-once；業務提交以冪等鍵、交易與目前證據/案件/政策版本檢查，過時結果不得覆寫人類決策。AI 不可用時收錄仍持續；規則/Evaluation 重播不能修改現行案件。
- **Q81 `local-operator-auth` — 第一版 onboarding 與存取。** 原生 mailops serve / setup / doctor（指令名候選）或 UI wizard：設定允許的 Graph delegated login、選擇現有個人信箱的資料夾/期間、System Registry、Codex runtime probe，再啟動真實同步；30 天/5 分鐘/每日對帳為既有可調預設。預設僅 loopback、同源 API、驗證 Host/Origin、CSRF 防護、個人本機 operator 的認證 session、後端 role+scope 檢查；不以 localhost 取代認證。單一 operator 可在本機被明確授予操作所需邏輯角色，稽核保存操作者；技術身份與業務負責人分離。Graph 憑證走支援 OAuth/正常登入與受保護 credential cache（OS 憑證庫優先）；不要複用/抽取 Graph Explorer 或 Codex token、不要把 secrets 放前端/DB/log。正式 Entra SSO、角色映射、多使用者與專用 mailbox 不是 Live MVP 前置；實際拒絕的操作停用並清楚標示，不繞過。
- **Q82 `live-runtime-contracts` — Codex/EDE 實作選型與契約。** 先以現有 CLI、支援的正常登入、可用且允許的執行方式做實際 Extract/Decide、規則候選輸出；schema 版本、request ID、evidence/candidate IDs、結果/錯誤、模型/CLI/Prompt/Ruleset 版本；輸出校驗、timeout、限量、取消、隔離 working directory、最小權限，不給 AI Graph/DB/業務寫入、不可將郵件當指令。保留通用 provider seam，不先做未開放 API adapters。DSL 按 Round 8 受限 metadata + CEL/Expr，推薦 CEL 作第一個實測候選（不是已定案）；以真實 verified samples、靜態檢查、資源限制及安全性短 spike 決定，不做雙引擎平台；人工核准、版本回滾與比較 gate 不變。
- **Q83 `snapshot-and-restore` — 備份與升級。** SQLite Online Backup API 或同等一致性快照；不能在 WAL 活動時只複製主 DB。備份涵蓋 DB、必要外部證據檔（若有，需一致性 manifest/暫停變更）、配置/版本、jobs/checkpoint/audit，不含可直接使用的登入憑證；受控本機/核准目的地及適當加密。建議每日及 migration 前備份；保存期/數量可配置、不宣稱公司正式保存政策。實際 restore 演練先在隔離資料目錄驗證 DB、版本及 scope，停 worker，恢復後重驗身份、對帳/重播，保留人類操作及稽核；不得直接接續過期 cursor 或靜默啟用副作用。Migration 失敗停止升級、保留原資料和版本；回退以可驗證快照與相容程式為準。
- **Q84 `operator-first-ops` — 個人可持續使用與診斷。** 一個啟動入口、可選 OS 登入後自啟、graceful stop、單 DB instance lock、可設定資料目錄，瀏覽器關閉不等於 Engine 停止；睡眠/關機時不假稱持續同步，下次啟動接續。UI System Health 顯示 Graph auth、最後同步/對帳、資料缺口、queue/重試、Codex 狀態與版本、DB schema/備份；手動 Sync/Reconcile/Retry/暫停分析，必要時匯出去敏診斷；日誌結構化、輪替、trace/job ID，不含正文、token、cursor 原文；稽核另存。最小 CI build/lint/關鍵 invariant/failure tests，優先真實端到端，不要求大規模 offline fixture。
- **Q85 `production-separated` — 階段與上線條件。** Live POC/MVP 同一實際信箱，獨立 MailOps 本地操作可真正保存，Shadow 限制正式副作用（不得自動寄信/改 Outlook/外部正式卡片），演練派工與真實回覆證據清楚分開。Production 另核准專用信箱、scoped app-only、正式 Codex 身份與資料用途、主機/TLS/SSO、團隊範圍、保存/備份/營運 owner、正式通知/派工及 rollback；先 assisted，再按 Round 12 各系統/操作品質 gate 受控啟用。以設定+後端 policy fail closed 控制，不只 UI toggle；本地/正式資料隔離，不靜默搬移測試資料或結果；可停受影響自動化、保持允許的收錄及人工審核。SQLite 仍可用於單機正式部署，只有實測容量、HA、多 writer 等需求才重新評估 DB，不預定大型 infra。公司上線審批不作為現有權限內 Live POC/MVP 開發交付前置。

### 本輪技術查核（2026-12-08）

- Go embed: https://pkg.go.dev/embed — 靜態資源可在 build 時嵌入 binary、由 HTTP server 提供；不含 Codex CLI/資料庫檔案或使用者登入憑證。
- SQLite WAL: https://www.sqlite.org/wal.html — reader/writer 可並行，WAL 限同主機、不可放跨主機網路磁碟；仍需管理寫入交易。
- SQLite Online Backup: https://sqlite.org/backup.html — 可對活躍 DB 建立一致性快照；需實際 restore 驗證。外部證據與配置一致性為本產品的額外設計要求。
- Codex CLI、Graph、EDE 技術與權限沿用已完成 [AI Runtime](11-ai-runtime.md)、[郵件同步可靠性](05-email-reliability.md)、[EDE](14-evolutionary-decision-engine.md) 與 [平台核准條件](02-platform-and-policy.md)；未在此環境運行真實郵件或 CLI。

### 保留事項

實際 OS、公司現有 App/CLI 登入與允許用途、SQLite driver、確切 API/schema/DSL、資料保存期限、SLA 值、正式通知與正式身份及部署容量均未驗證或尚待實作/驗收。Q77–Q85 已由使用者確認，故本地決策票結案，解除最終驗收票的規劃阻擋；不提前決定驗收數值或關閉驗收票。未啟動獨立研究代理；直接查閱上述官方技術文件。

## Handoff — Round 16

[驗收標準與 MVP 範圍](08-acceptance.md) 可開始。沿用上列方案，下一輪決定最小真實端到端 POC、持續可用 MVP、必要故障測試及實際驗收證據；正式營運另設品質與授權閘門。規劃結案不代表程式已交付或上線。


## Final handoff — Round 16

[驗收標準與 MVP 範圍](08-acceptance.md) 已確認 Q86–Q93 並結案。依 [最終實作規格](../IMPLEMENTATION-SPEC.md) 的 M1–M6 與 A01–A12 進行後續實作及真實驗收；實際環境、驅動與 DSL 等仍依實測決定，Production 核准與正式自動化資格獨立。
