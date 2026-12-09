# Wayfinder Map：MailOps 獨立產品

標籤：`wayfinder:map`
狀態：closed（2026-12-09 Round 16 使用者確認 Q86–Q93）；有效範圍 15/15 張決策完成（100%），另 1 張移出範圍；未結案／待阻擋規劃票皆為 0。實作、Live 驗收及 Production 核准並未完成。最終交付入口：[IMPLEMENTATION-SPEC.md](IMPLEMENTATION-SPEC.md)。

## Destination

形成可交付實作及驗收的獨立 MailOps 產品規格：可靠收錄 Outlook 來信，以獨立問題建單、分類派工、觀測回覆、追蹤及人工結案；完整 Web UI 可獨立使用，預留 Aigile 整合契約，但不以 Aigile 接入為成功條件。

## Notes

- **Reality-first & Live-first（2026-12-08 使用者追加確認）**：POC 與 MVP 均以使用者自己的現有公司 Outlook、歷史及持續收錄的真實相關郵件為主要資料來源，優先驗證 Live Graph、Codex、EDE 與完整 UI；不以正式產品上線審批為開發／交付前置。公開真實資料集可選作快速預檢，Mock／offline fixtures 僅保留少量必要輔助，不建置大型合成資料流程。Shadow 隔離正式副作用而非真實資料。現有權限及允許用途仍須遵守，不繞過租戶或資料處理限制。詳見[修訂決策](tickets/02-platform-and-policy.md#reality-first--live-first-修訂2026-12-08)。

- MailOps First, Integration Ready：不依賴 Aigile 的重構、服務、帳號、資料庫或卡片 API 即能獨立執行與操作。Aigile 整合待 MailOps 功能與 UI 驗證後再評估。
- 以獨立問題為案件管理單位，Email 為來源與歷程；案件可關聯多封郵件與多個對話。派工是責任歸屬，不是轉寄郵件。
- 優先降低漏信、漏追蹤與錯誤結案風險，而非追求全自動化。
- Round 1：Distribution List 收信、Outlook 回覆、已有明確 System / Owner Mapping、M365 與 Power Platform 可用、允許內部自建；Graph Explorer 已由使用者測試讀取郵件。不等同正式應用授權。
- Round 2：POC 使用個人信箱，回覆 CC 部門 DL；未來申請專用追蹤信箱。POC/MVP 使用現有個人信箱的相關歷史郵件；正式信箱歷史回填及 Mail Flow Rules 於上線前核准。
- Round 3：高信心自動開卡派工、低信心人工審核（上線後的目標；POC 採 Shadow Mode）；自動化門檻及安全核准機制於 Round 12 確認設計方向，正式啟用仍須驗證及核准。
- Round 4：Go、SQLite、Shadow Mode、獨立 React + Vite + TypeScript UI；產品本身優先完成，Aigile 只是未來的可選整合。使用者未要求正式部署語言以外的框架、資料庫存取工具或佇列技術定案。
- Round 5：郵件採 hybrid 範圍、排除紀錄可復核、單一主責加協作者、完整 System Registry、可替換 AI Provider。公司目前僅有 Codex，沒有開放一般 LLM API；優先實測現有 Codex 使用方式；正式服務身份及無人值守授權於上線前確認，不以技術可用性推定資料使用許可。
- Round 6：Codex CLI first、Generative/Decision 雙能力、通用 LLM API + Mock、Agent 只輸出結構化結果。Benchmark，並以日常操作累積人工分類、郵件關聯/合併與修正標註；每次 AI 判斷均須可追溯。
- Round 7：verified 標註、full 人工整理、conservative 關聯、versioned dataset、reviewed 發布。新增使用者構想：AI 建立並改善可執行的決策規則，使確定問題可不依賴模型推論；規則表達方式、觸發、核准與 MVP 範圍於 Round 8 確認。
- Round 8：受限 DSL、Rules First、人工觸發演進、完整規則治理、MVP 最小閉環。CEL/Expr 為候選，Round 15 確認 CEL 優先實測、最終 DSL 仍待驗證；禁止自動發布及任意程式執行。
- Round 9：可設定歷史與資料夾範圍、Delta Polling + checkpoint + 對帳及補抓、附件按需、同步/處理健康與觀測邊界分離；30 天與 5 分鐘是建議預設，尚未實測。
- 已讀 Aigile main 的 README、API Reference、GLOSSARY、src/cards.js 與 tracker 說明；現有 AI 身份不能直接指派他人。保留研究紀錄但不作為 MailOps POC 阻塞條件。
- 尚未指定獨立 MailOps 的 repo/issue tracker；暫保留本地 Markdown。未修改 Aigile repo、建立外部 issue、讀取實際公司信件或執行任何郵件操作。
- 正式 IT／資安／Codex／資料治理審批是 Production gate，不阻塞 Live POC/MVP 的規劃及交付；若某項現有操作實際被拒或不允許，僅停用該操作、保留待處理狀態，不繞過限制或假稱已通過實測。

## Decisions so far

- [郵件入口與回覆邊界（POC）](tickets/01-intake-and-reply.md)：個人 Outlook 先做 POC；沿用部門 DL 與 CC 回覆，不寄重複派工信，正式改用獨立信箱，IT 設定與歷史回填另案。
- [案件定義及狀態語意（核心）](tickets/03-ticket-boundary.md)：以獨立問題為單位；觀測回覆不等於結案，結案後新信由人工判斷是否重開。
- [MailOps 產品定位、Engine 技術與 POC 邊界](tickets/10-engine-stack.md)：獨立產品優先；Go、SQLite、Shadow Mode、獨立 UI；MailOps 管理完整案件生命週期，Aigile 不阻塞 POC 或產品交付。

- [系統分類與派工規則（核心）](tickets/04-routing-policy.md)：Q17–21 已確認；安全閾值、評估及 runtime 另案。

- [AI Runtime 與決策模型](tickets/11-ai-runtime.md)：CLI first、雙能力、通用 API/Mock、受限 Agent；實際授權及執行驗證另案。

- [人工案件整理與標註流程](tickets/13-human-review.md)：完整可追溯人工整理、確認標註、保守關聯；評估治理已確認，具體門檻另案。

- [可演進式決策引擎](tickets/14-evolutionary-decision-engine.md)：受限 DSL、規則優先、人工觸發演進、版本化測試與核准發布，MVP 包含最小閉環。

- [郵件同步行為與觀測邊界](tickets/15-sync-policy.md)：可設定範圍、delta poll、按需附件與可觀測性；公司實測與授權另案。

- [SLA、提醒與管理指標](tickets/06-sla-and-insights.md)：多維度狀態、案件語意有效回覆、三種計時、可配置 SLA 政策、受控暫停、政策式提醒；統計及權限細節見 Dashboard 治理決策。

- [Dashboard 指標、操作權限與稽核](tickets/16-dashboard-and-governance.md)：案件導向、事件與快照可追溯、下鑽及工作佇列、範圍授權、追加式稽核、版本化 SLA 與隔離 Shadow；正式授權及數值另案。

- [分類品質與自動化門檻](tickets/12-ai-evaluation.md)：多層 Benchmark、版本化保留集、風險門檻與證據閘門、比較式 EDE 發布、持續評估及分階段受控啟用；正式資料授權與實測另案。

- [既有平台、授權與資安限制](tickets/02-platform-and-policy.md)：POC delegated 唯讀、正式 scoped app-only、限定觀測、核准 Codex、資料最小化、選配整合及分階段核准；Reality-first & Live-first 修訂：POC/MVP 使用現有個人信箱與真實郵件；正式公司審批留至 Production，現有權限內先實測。

- [郵件同步可靠性與關聯策略](tickets/05-email-reliability.md)：Live per-folder delta、有限歷史匯入及基線、分層識別、證據優先關聯、原子 checkpoint、對帳復原、證據保留與真實端到端驗證；技術實測待執行。

- [MailOps 獨立部署與上線條件](tickets/07-platform-selection.md)：原生本機模組化單體、獨立 monorepo 與版本化 REST、持久 SQLite/worker、本機 operator、Codex CLI/CEL 優先實測、一致性備份及日常維運；Live MVP 與 Production 分離。

- [驗收標準與 MVP 範圍](tickets/08-acceptance.md)：Live vertical slice、最小完整產品、真實證據驗收、功能與統計品質分離、試行 SLA、EDE 最小閉環、六階段 tracer-bullet 交付及證據式 handoff；詳見[最終實作規格](IMPLEMENTATION-SPEC.md)。

## Not yet specified

無剩餘規劃決策。實作階段的環境驗證（實際 OS/driver、Graph/Codex 登入與允許用途、provider 契約、CEL 優先實測及最終 DSL、真實負載／品質、試行 SLA 與來源設定）見 [最終實作規格](IMPLEMENTATION-SPEC.md) 第 8 節；不是已完成的實測，也不是新規劃票。正式信箱、app-only、企業身份、資料保存、正式 SLA／通知及公司核准留至 Production，見 [平台與資安研究](research/round13-platform-and-policy.md) 及 [平台政策決策](tickets/02-platform-and-policy.md)。均不阻塞現有允許範圍內的 Live POC/MVP 開發交付；若實際權限不足，應記錄阻礙而非繞過或宣稱通過。

## Out of scope

- 自動替系統負責人作出客訴回覆或承諾。
- 改造服務部既有客訴系統、跨部門全部流程。
- Aigile 實際接入、雙向同步及原生模組開發：獨立產品完成後另立規劃；保留 [Aigile 整合契約及權限可行性](tickets/09-aigile-integration.md) 的既有研究作參考，預留整合能力仍在範圍內。
- 實際實作上線（本 Map 的目的為規劃）。
