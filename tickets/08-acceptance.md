# 驗收標準與 MVP 範圍

標籤：`wayfinder:grilling`
狀態：closed（2026-12-09 Round 16 使用者確認 Q86–Q93；Wayfinder 規劃結案，實作與 Live 驗收尚未執行）
上層：[Wayfinder Map](../MAP.md)

## Question

定義最小 Live POC/MVP 範圍、現有個人信箱內的代表性真實歷史及持續流入郵件、漏信對帳率、分類召回率與誤派率、郵件關聯、提醒及權限驗收；設定人工審查與回退機制，決定上線門檻。

## Blocked by

- [MailOps 獨立部署與上線條件](07-platform-selection.md)
- [案件定義及狀態語意](03-ticket-boundary.md)
- [系統分類與派工規則](04-routing-policy.md)
- [SLA、提醒與管理指標](06-sla-and-insights.md)
- [Dashboard 指標、操作權限與稽核](16-dashboard-and-governance.md)
- [分類品質與自動化門檻](12-ai-evaluation.md)
- [人工案件整理與標註流程](13-human-review.md)
- [可演進式決策引擎](14-evolutionary-decision-engine.md)（已確認納入 MVP）
- [郵件同步行為與觀測邊界](15-sync-policy.md)
- [郵件同步可靠性與關聯策略](05-email-reliability.md)（已確認；Live 實測待執行）


## Scope update — Round 4

- POC 驗收不需要 Aigile。獨立 UI 應能驗證完整流程：郵件收錄與分類、例外審核、案件關聯、模擬派工、回覆歷程、狀態調整及手動結案/重開、管理指標。
- Shadow Mode 的人工作業與 AI 結果只作用於本地 POC 資料；不自動寄信、不修改 Outlook、不建立正式外部卡片。顯示模擬與真實觀測事件的差異。
- 待定：試點郵件範圍、樣本量、數值門檻、UI 細節、正式獨立模式的上線條件及權限。


## Round 6 update

MVP 包含日常 UI 人工分類、關聯及修正，以及 AI 判斷/人工變更可追溯和人工標註測試集。Codex CLI 優先實測、通用 LLM API adapter 契約（Mock 僅必要輔助），Generative/Decision 分離、Agent 不直接執行操作。實際評估數值、資料集規則、真實郵件授權仍待定。

## Round 7 update

人工整理及標註治理已確認。EDE 新增候選方向；若 Round 8 確認納入 POC，驗收至少包含可執行受限規則、可解釋決策、未命中/衝突回退、AI 產生候選、隔離重播比較、人工核准、版本化及回滾；不得以 AI 使用量下降取代品質驗收。


## Round 8 update

EDE 已確定為 MVP 的必要最小閉環。驗收必含受限 DSL、規則優先與未命中/衝突回退、人工觸發 AI 候選、靜態驗證、版本化隔離 Replay/Shadow、人工核准、啟用/停用/回滾、稽核。不得執行任意程式碼、讓規則自行結案或覆蓋人工決定。具體 DSL、數值與測試集仍待定。


## Round 9 update

同步政策已確認。驗收應包含可配置日期及資料夾、手動補抓與對帳、delta checkpoint 持久化、重試不重複建案、停機恢復、失效 token 與同步缺口標示、附件按需、AI 不可用時仍可收錄核准郵件；觀測證據不足不得宣告未回覆或已結案。以現有個人信箱實測；正式追蹤信箱與公司上線審批另案。

## Round 10 update

SLA 方向已確認；驗收應覆蓋獨立生命週期／等待／SLA／追蹤控制及觀測健康、按案件判斷有效回覆與實質進展、首次回覆與追蹤時限及案件年齡、可配置工作日曆和優先級、受控暫停與恢復、違約歷史保留、政策式去重提醒及升級的 Shadow 模擬。至少涵蓋一信多案件僅回答其一、同步延遲、等待外部及人工結案／重開等情境。具體數值、樣本與正式啟用條件仍待確認；統計口徑見 Round 11 更新。

## Round 11 update

驗收範圍應依 [Dashboard 指標、操作權限與稽核](16-dashboard-and-governance.md) 的已確認決策涵蓋：案件指標及事件／快照／歷史修正、可判定母體與資料涵蓋率、授權下鑽及例外佇列、角色與資料範圍（含拒絕越權）、追加式稽核、政策版本遷移與原違約歷史保留、Shadow 對正式通知／Outlook／外部卡片等副作用的隔離。實際測試資料、門檻、案例細節與正式啟用條件仍須由本票決定。

## Round 12 update

依 [分類品質與自動化門檻](12-ai-evaluation.md) 驗收多層 Benchmark、已驗證標註及隔離保留集、明確統計分母與未知資料處理、證據／品質閘門與 Auto / Review / Deferred 回退、AI Only／現行 Hybrid／候選 Hybrid 比較、人工核准與可回滾規則、持續評估、分階段啟用及暫停。公開／合成資料預檢不能取代本部門真實郵件驗收；正式操作需要授權代表性資料及充分統計證據。數值與樣本基準以該票原提案為規劃參考，不重複定義品質門檻；本票接續決定具體驗收配置、測試案例與上線條件。


## Round 13 update

依 [既有平台、授權與資安限制](02-platform-and-policy.md) 將 Live POC/MVP 功能與品質驗收和正式派工、通知及 Production 核准分開。至少驗證未核准時 fail closed、Mail.ReadWrite/Mail.Send 非必要、正式信箱 scope 內可讀且 scope 外拒絕（須核准的測試環境）、資料最小化、附件預設不送 AI、敏感資料與憑證隔離、AI 不可用或不允許處理該資料時保留待分析／人工審核（Mock 僅必要測試）及核准撤銷後停用相應功能。實際公司政策、租戶與 Codex 權限未驗證，不能以規劃結案、合成測試或 Graph Explorer 成功作正式授權證明。

## Live-first 修訂（Round 16 輸入）

POC 必須能以使用者現有 Outlook 及實際相關郵件完成至少一條真實端到端路徑；MVP 必須支援同一來源的持續同步、案件、人工審核、EDE、SLA、Dashboard 和可追溯操作。實際樣本與執行紀錄是驗收證據；不得用 mock/fixture 或公開資料集結果替代 Live 驗收。公開資料集可選用於短時間預檢，少量必要測試保留。正式公司審批、專用追蹤信箱、正式身份、通知及受控自動化的品質/授權 gate 均為 Production 獨立驗收；不成為 MVP 開發交付前置。實際無權操作必須保留阻礙及待處理狀態。具體功能與驗收數值仍由本票決定。見 [Reality-first & Live-first 修訂](02-platform-and-policy.md#reality-first--live-first-修訂2026-12-08)。

## Round 14 update

依 [郵件同步可靠性與關聯策略](05-email-reliability.md) 驗收 Live Graph list/delta、近期快速匯入與重疊基線、ID 集合對帳、分層去重、資料夾搬移、重啟/重播冪等性、故障恢復、Codex 暫停期間仍收錄、證據待補抓與不重複分析；以實際存在的 Reply/Forward、主旨變更、同 thread 多問題、跨 thread 同問題及不可觀測回覆案例驗證關聯與 SLA。少量故障注入僅補足不易自然重現情況，公開資料集選配、不替代真實驗收。30 天、5 分鐘與每日對帳為可調起點，不當作已驗證的容量、品質或硬性驗收門檻。仍等待部署票定案，再確認具體 MVP 驗收條件。


## Round 15 update — 最終驗收票可開始

[MailOps 獨立部署與上線條件](07-platform-selection.md) 已於 2026-12-09 確認 Q77–Q85 並結案；所有前置規劃票已關閉。當時本票為 open / unassigned，待 Round 16 確認；最終結論見下方 Resolution。

依已確認部署決策，最終驗收規格須涵蓋下列行為；這是既有決策的驗收輸入，當時尚非 Round 16 已確認門檻；以下保留歷史輸入：

- **原生本機產品**：Go 主程式提供同源 HTTP API、背景 worker、建置後嵌入的 React UI；現有 Codex CLI 另以子程序運行。MVP 不依賴 Docker、Redis、Kafka、Aigile 或大型中央部署，實際目標 OS 與工具鏈須 Live 驗證。
- **資料與作業可靠性**：持久 SQLite、版本化 migration、短交易、完整唯一約束、原子 checkpoint、job lease/重試與復原、冪等提交；AI 過時結果不得覆寫人工決策。重啟及休眠後接續，AI 暫停時仍能收錄。
- **首次使用與身份**：現有帳號的正常 Graph delegated login、真實郵件範圍、Codex probe、System Registry、開始同步；loopback 同源、認證 session、role+scope 後端檢查、憑證隔離與稽核；正式 SSO 非 Live MVP 前置。
- **Runtime 與規則**：真實 Codex 結構化 Extract/Decide、候選規則生成、證據及版本追溯、超時回退；CEL 優先短 spike 驗證受限 DSL，最終 DSL 依實測決定，不先做雙引擎平台。保留 Provider seam，不開發不必要的 API/Mock adapter。
- **備份與日常維運**：一致性快照、migration 前備份、隔離還原演練、restore 後對帳、工作與人工歷程保存；UI 顯示真實同步/queue/Codex/backup 狀態，支援必要維運命令及去敏診斷。
- **Live-first 驗收**：以現有真實郵件證明 POC 一條端到端路徑、MVP 日常持續可用；僅少量必要故障測試，公開資料集選配；未實測案例明確列為未驗證。正式專用信箱、app-only、SSO、中央部署、公司上線審批與正式通知/派工另設 Production gate，不阻塞現有權限內的 Live MVP 開發交付。Shadow 仍隔離正式副作用。

Round 16 須決定 Live POC 與 Live MVP 的具體交付清單、最小真實驗收證據、功能與品質達標／未驗證的區別、故障情境及後續交付方式；不另造大規模離線驗收架構。正式自動化的既有品質目標及充分統計證據要求不因 MVP 驗收而降低。

## Resolution — Round 16（2026-12-09，使用者確認）

使用者明確確認 Q86–Q93 全部推薦方案，並要求完成 Wayfinder 結案及最終實作交付規格。下列八項為已確認決議，原提案的規劃基準與例示仍不等於已實測結果或正式公司政策。所有先前已結案決策繼續有效，Reality-first & Live-first 修訂優先於早期 synthetic-first 或將 Production 審批提前的歷史敘述。

The finalized [implementation specification](../IMPLEMENTATION-SPEC.md) contains traceable requirements R01–R14, acceptance scenarios A01–A12, and milestones M1–M6. It is the consolidated handoff; the closed decision tickets remain authoritative.

- Q86 `live-vertical-slice`: first POC milestone uses actual permitted personal Outlook mail and observed related reply, real Graph/Codex, durable SQLite, case/owner recommendation, Web UI review and verified annotation, persisted reply tracking and restart. No synthetic-first infrastructure.
- Q87 `complete-minimal-product`: full minimal independent Live MVP capability set in implementation spec R01-R14; preserve sync/evidence, real AI, case lifecycle/registry/review, SLA, dashboard, evaluation, EDE minimal complete loop, scoped auth/audit and local ops. No optional platform dependency. POC is first slice, not replacement product.
- Q88 `live-evidence-acceptance`: actual historical and newly arriving mail, repeated real sync/restart, actual Graph and Codex and operator verification; independently enumerate IDs in declared stable/cutoff scope, zero unresolved differences to declare that tested set complete, no duplicate business effects on replay. Require A01-A12 evidence as appropriate (LIVE/REPLAY/TARGETED); label PASS/FAIL/BLOCKED/NOT_OBSERVED; rare faults/edge cases use minimal controlled checks, not fabricated live results. No artificial sample quota or calendar wait; document coverage and real blockers. Core mandatory live paths and safety tests must pass, noncritical residual risk explicitly dispositioned.
- Q89 `functional-quality-separated`: local functional/safety acceptance and actual quality measurement are separate from formal statistical automation qualification. Resolve observed critical misses/unsafe effects before accepting tested scope; actual verified labels and per-task counts/denominators, uncertainty, review/exclusions, report raw and assisted results; keep unqualified operations manual/isolated Shadow. Prior Round 12 quality gates/95% evidence and formal automation approval remain unchanged; do not gate local MVP on production-grade corpus, two-week period or company rollout approval.
- Q90 `configurable-trial-sla`: local trial policy with operator-specified calendar/timezone/priority/deadlines and versioned audit; deterministic examples P2 4h/8h 24x7 and a working-hours calendar are tests, not official values. Initial follow-up anchor earliest evidenced actionable event; meaningful progress or approved adjustment updates follow-up; first effective reply only satisfies first clock; waiting/pause alone stops neither obligation, preserve age and breaches; reopen retains initial response history and sets next follow-up. Unknown/estimated separate. Formal SLA/notification policy stays Production.
- Q91 `verified-ede-loop`: MVP demonstrates actual verified real samples -> actual Codex restricted candidate -> validation -> versioned three-way comparison -> human-approved isolated Shadow execution -> fallback/conflict handling -> disable/rollback. If operational gate lacks sufficient evidence, isolated approved test execution is not operational release; if no safe demonstrable candidate, loop remains incomplete. No auto-publication, holdout leakage or mutation of current case data by replay.
- Q92 `tracer-bullet-delivery`: implement six end-to-end incremental milestones in the derived spec (live slice, reliable mail, case workflow, tracking/dashboard, learning loop, Live MVP release). Verify OS/Graph/Codex early, retain real data across milestones, small targeted tests, minimal optional public preflight. No big-bang mock architecture, no actual coding in this map.
- Q93 `evidence-based-handoff`: handoff independent source/build/run, migrations, safe config, docs/API contracts, operator runbook, minimal CI/tests, actual acceptance evidence and known limitations; no sensitive mail/credentials in deliverables. Required core functional/live/safety/restore checks pass before calling MVP accepted; blocked/failing work honestly tracked, no unsupported claims. Production gate separate, no external integration dependency. The implementation specification is finalized by this confirmation. Implementation tickets belong to the subsequent delivery phase; the local map remains the decision index.

## Closure and handoff

所有有效範圍內的規劃依賴已結案。功能與驗收方向已定，現有環境事實於實作時驗證；Production 審批及正式自動化資格獨立處理。未執行 Outlook、Codex、Benchmark、DSL spike、程式建置或部署，不宣稱任何實測／上線門檻已通過。

Wayfinder is closed as planning, not product delivery. Start with M1 in the [final implementation specification](../IMPLEMENTATION-SPEC.md); do not reopen settled product choices unless real evidence invalidates a material assumption. Report actual blockers rather than substituting a mock for a required live pass. No external issue tracker or product repository was changed.
