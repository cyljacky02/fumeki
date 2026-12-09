# 可演進式決策引擎（EDE）

標籤：`wayfinder:grilling`
狀態：closed（Round 8 已確認設計方向；具體 DSL 與驗收數值另案）
上層：[Wayfinder Map](../MAP.md)

## Question

如何讓 AI 從已驗證標註及歷史決策發現規律，產生、修訂和測試可重複執行的決策規則，減少推論需求，又不犧牲相關案件召回率與追蹤完整性？

## Blocked by

- 無：案件定義、人工整理與 Runtime 已確定。具體發布門檻需與 [分類品質與自動化門檻](12-ai-evaluation.md) 一致。

## Confirmed requirement — Round 7

使用者希望 AI create/improve 規則，將例如關鍵字的 filtering/classification 寫成可執行的程式規則，而不是每次完全依賴 AI 推論。延續已確認的人工審核、版本化標註、保守關聯、先評估再人工核准。

## Round 8 proposals (not yet confirmed)

- Runtime：Go 固定硬限制與身份/去重/同步，接著以版本化規則回答各決策欄位；部分匹配只是候選，明確無法決定、缺資料或衝突回退模型或人工。已知案件回覆優先核對，不因新信的排除規則中斷既有追蹤。重要操作由 Go Policy 處理，不能由規則自行執行；不得自動結案、自動合併既有案件或越權收信。規則不改變 Outlook。仍須補上未被規則解決的摘要或問題抽取等步驟。
- Rule format：受限、可型別檢查的表達式（CEL / Expr）+ JSON 或 YAML metadata、受控 action enums；UI 以可讀條件呈現。只提供 allowlisted fields/functions，限制輸入、運算及時間；預先編譯，無檔案、網路、任意 shell、SQL、外部工具與 DB mutation。必要時由開發者走正常 code review 修改 Go core，而非 runtime 自動執行 AI 產生的任意 Go。
- Evolution：Codex 使用經核准的開發樣本與錯誤摘要，產生候選規則、理由、正反例及測試；不得存取保留測試集或直接發布。手動觸發優先，可後續排程產生建議；人工核准才啟用。測試集要防反覆調參；按時間重播且不使用未來證據。
- Rule lifecycle：draft -> validated -> replay/shadow -> approved -> active -> superseded/disabled；不可變 rule version、active ruleset version，原子切換與回滾，保存每次匹配、衝突、回退及證據。變更新舊規則包的差異，保留人工決定；重跑歷史只做隔離比較或另行批准，不能改歷史工單。
- Gate：比較 baseline 和 candidate 的漏判、誤排除、誤合併、誤派、覆蓋率、模型呼叫量/延遲與人工審核量；排除規則特別審慎，不能只看命中率。保存原因、支持樣本數、有效範圍、負例、來源版本與核准人；規則命中不代表正確。
- UI：Rule Studio，候選列表、條件/結果、命中郵件與反例、差異、Benchmark、試跑、核准、停用/回滾；POC 先做最小閉環。Rule version 不覆蓋已確認的人工分類或標註。

## Technical references (checked 2026-12-08)

- CEL: https://cel.dev/ ; Go implementation https://github.com/cel-expr/cel-go ; type-check then evaluate against controlled input. Non-Turing complete does not remove the need for resource limits and safe host bindings.
- Expr: https://expr-lang.org/ ; Go-centric typed, terminating, side-effect-free expressions with controlled inputs. Both candidates; not benchmarked or selected.

## Round 8 decisions requested

Q32：受限 DSL（JSON/YAML metadata + CEL/Expr）優先，進階 Go core 改動另走 code review？
Q33：逐項判斷規則優先，無法決定或衝突回退 AI/人工；排除與關聯採保守策略？
Q34：POC 人工啟動 AI 規則演進，未來排程僅產生建議、不自動發布？
Q35：版本化規則包、離線測試/Shadow、人工核准、可停用回滾；不可改硬限制或人工決定？
Q36：Rule Studio 最小可用閉環納入 POC，完整自動演進之後再擴充？


## Resolution — Round 8

- Q32 `dsl`：JSON/YAML metadata + 受限表達式語言；CEL 與 Expr 是候選，未選定實作。不得動態執行任意 Go、Shell 或允許規則直接存取資料庫/網路。
- Q33 `rules-first`：逐項決策先由已核准規則回答；未命中、缺證據或衝突回退 AI / 人工。核心硬限制及既有案件保守關聯不得被規則繞過。
- Q34 `manual-first`：POC 由人工觸發 Evolution AI；未來可定期產生候選，不自動發布。
- Q35 `full`：版本化規則、靜態驗證、隔離 Benchmark/Shadow、人工核准、發布、停用及回滾。已核准的人類決定不因重新分類被覆蓋。
- Q36 `closed-loop`：MVP 必含 Rule Studio 的最小完整閉環，從候選生成到驗證、核准、執行及回滾；通用規則平台與自動化演進不在首版必要範圍。

此票結束於設計決策，不代表已實作或驗證 DSL。品質門檻由分類品質與自動化門檻票決定；真實資料/模型的使用仍需授權。

## Round 15 選型交叉引用

[MailOps 獨立部署與上線條件](07-platform-selection.md) Q82 已確認 CEL 優先作第一個 Live 實測候選，以真實已驗證樣本驗證型別、受限執行、資源限制、正確性及安全性。未決定最終 DSL，保留 Expr 候選而非要求兩套引擎實作。原規則治理與最小閉環不變。
