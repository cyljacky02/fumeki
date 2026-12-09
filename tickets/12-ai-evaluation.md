# 分類品質與自動化門檻

標籤：`wayfinder:grilling`
狀態：closed（Round 12 使用者確認；本地決策紀錄，非正式上線核准）
上層：[Wayfinder Map](../MAP.md)

## Question

如何衡量是否漏掉需要處理的問題、誤派、重複開卡、誤合併或錯誤排除？如何建立人類標註的測試集、評估 provider 並決定每個判斷的人工覆核/自動化門檻？

## Blocked by

- [系統分類與派工規則](04-routing-policy.md)
- [AI Runtime 與決策模型](11-ai-runtime.md)（執行實測之前；評估資料與指標可並行設計）

## Proposed approach (not yet approved)

Shadow Mode 記錄每個判斷的證據、模型版本、prompt/registry 版本、候選 ID、輸出與人工修正。以人工標註代表性案例（相關/無關/僅知會/不確定、多問題/多系統、改主題、轉寄、追問、不同 thread 同問題、結案回覆）；分開衡量相關案件 recall、分類 precision、主責正確率、誤合併/拆分率、審核比例、延遲及失敗率。不能以 LLM 自報 0.95 當作 95% 準確率；decision model 分數亦需在本部門樣本校準。以實際個人信箱的代表性案例和日常人工標註為主；公開資料集／合成資料只能補充，不宣稱代表本部門真實分類品質。

門檻未定；優先降低漏判，低信心或無可驗證證據送人工審核，AI 不可自行結案。避免對員工績效作模型評分。

## Confirmed — Round 6

- Q26：Benchmark；將每次 AI 分類、將多封郵件關聯為案件的判斷，以及人工分類、合併、關聯與修正納入紀錄。操作介面可人工分類、關聯及修正，並藉日常操作累積人工標註測試集。
- 此為產品能力，而非單次 POC 評估；不表示已同意自動訓練或發布模型。

## Round 7 confirmed direction and proposed details

- Prediction / operation audit / verified label 分離；原始預測不可被更正覆蓋，人工操作可產生待確認標註，唯有明確確認的有效標註才能入評估集。轉派因人員休假、結案後新資訊等非 AI 錯誤。記錄標註時間及原因、標註對象、當時可用證據與版本；允許後續更正及排除。
- Benchmark 以郵件分類、問題抽取、關聯決策、案件群組及指派分開衡量。相關案件召回率、誤排除、誤合併/漏合併、重複開案、主責正確率及人工介入比例；報告樣本數、實際覆蓋率、延遲與失敗率。
- 從排除區、高信心自動判斷和人工待審區抽樣；不要只從錯誤案例建立評估資料。
- 建立版本化的評估資料集；同一案件或相關郵件對話不能跨開發樣本與保留測試集，避免資料洩漏；重播只用原始決策時間已可取得的證據與候選集，保留版本化標準答案。
- 使用驗證資料調整提示、規則與門檻；測試集隔離，不提供給 few-shot / RAG / prompt tuning。新策略先以 Shadow Mode 或離線評估比較、人工核准才生效；未核准不可自行 fine-tune 或把公司郵件輸出外部服務。保存與刪除依公司政策。
- 自動化門檻仍未指定；不可將 LLM 自報信心當校準機率。

人工操作與關聯治理見 [人工案件整理與標註流程](13-human-review.md)。

## Confirmed — Round 7

Q30 versioned：資料集版本化、代表性抽樣、相關案件/對話分組隔離、按決策時間重播；保留測試集不供生成或調整規則使用。
Q31 reviewed：新版策略先 Benchmark、人工核准才發布；包括新增的規則版本，不能自行上線。人工修正的標註須明確確認（Q27）。

具體樣本數、接受閾值、規則與 AI 的品質/覆蓋率指標仍待定。增加比較規則與模型混合流程，衡量漏掉 actionable issue、誤排除、誤合併、誤派、AI 呼叫量、人工審核負擔、延遲；不能用少呼叫 AI 換取不可接受的漏判。使用未參與規則生成的凍結驗證集；獨立保留測試集需避免反覆調參污染。未核准的資料不送外部服務。見 [可演進式決策引擎](14-evolutionary-decision-engine.md)。

## Resolution — Round 12（2026-12-08）

使用者確認：Q55 `multi-stage-benchmark`、Q56 `versioned-holdout`、Q57 `risk-based-gates`、Q58 `evidence-gated`、Q59 `comparative-release-gate`、Q60 `continuous-evaluation`、Q61 `progressive-activation`。七項設計方向均採原推薦方案；Round 6–11 的既有決策仍有效。

以下保留 Round 12 原提案的具體條件作為規劃基準。數值（包含品質門檻、資料分組、樣本目標、抽樣頻率、Shadow 期間）是設計目標／建議預設，非實測結果或既有公司政策；正式啟用須依授權與代表性證據驗證。缺少證據的操作範圍維持 Shadow / 人工審核。

- Q55 `multi-stage-benchmark`: evaluate intake classification, issue extraction, system classification, case correlation, assignment, effective reply / meaningful progress assessment and end-to-end output separately. Report precision/recall/F1, per-system results, missed issues, false exclusions, duplicate cases, false/missed links, incorrect primary assignment, review burden, automation coverage, AI calls, latency and failure rate. Match predicted and verified independent issues consistently; generic inbox review alone does not count as an identified issue. Distinguish raw model/rules outcomes from end-to-end outcomes after human review. Use the approved observation boundary and report unknowns/coverage separately; sync omissions are a separate health measure, not silently attributed to classification.
- Q56 `versioned-holdout`: proposed development/validation/holdout split 60/20/20, adjustable to available volume, grouped by related issues and threads to prevent leakage. Initial pilot target 200 independent case/thread groups, not a sufficient production sample by itself. Include positives, negatives, informational mail, uncertain candidates, multi-issue/system/thread, replies/forwards, reopened/new problems, excluded/high-confidence/review queues, duplicate messages, conflicting rules, provider failures and prompt injection. Human verified labels from decision-time evidence; ambiguous labels separately adjudicated. Keep representative evaluation and oversampled challenge cases separate (or weight stratified results appropriately); freeze holdout, no prompt/rule/RAG development access, use fresh holdouts after iterative releases. Use real mailbox cases as the primary evaluation source, with optional public-data preflight and minimal targeted synthetic edge cases; respect existing data-use permissions.
- Q57 `risk-based-gates`: proposed production gates within authorized/evaluated scope: actionable-issue detection recall >=98% (verified actionable issues, before final manual correction), false exclusion <=1% (verified actionable issues explicitly judged no-case), auto-create precision >=98% (automatic new-case decisions), auto-assign primary correctness >=99% (automatic primary assignments), auto-link precision >=99% (automatic links; only unique clear nonconflicting targets), automatic no-case decision precision >=99.5% (automatic exclusions confirmed non-actionable). Report actual counts, denominators, per-action coverage and subgroup performance; no action qualifies by aggregate accuracy alone. Require one-sided 95% lower confidence bound on success (upper bound for false exclusion) using independent decisions or group-aware estimation. Under independent trials with zero errors, 149, 299, 598 observations are illustrative minima for 98%, 99%, 99.5% lower bounds; correlated records must not be counted as independent. Mandatory challenge tests: no observed missed critical case, unauthorized action, automatic closure/merge of existing cases, or override of confirmed human decisions. Insufficient samples, uncertain labels or failing scope -> manual/Shadow. Thresholds proposed, not measured or official.
- Q58 `evidence-gated`: Go Policy validates allowed candidate IDs, evidence, current registry and owner, scope, rules/model calibration and version gates, conflicts and data sufficiency, then decides Auto / Review / Deferred. No direct AI mutation. Model self-confidence is not correctness; score bands may be used only if validated/calibrated per task and scope. A rule match alone is not authorization. Unknown/ambiguous systems, conflicting rule/model evidence, cross-thread or multi-case ambiguity, missing/failed provider evidence -> review or recoverable pending state; retain all classification records. Only validated narrow no-case rules may qualify for automatic exclusion; no automatic exclusion on LLM self-score alone. No automatic closure, reopening or merging existing cases. Human corrections are authoritative. Shadow only simulates external operational effects.
- Q59 `comparative-release-gate`: compare AI-only baseline, active rules-first hybrid and candidate rules-first hybrid on the same versioned decision-time replay; report quality, per-rule support and false positives, rule full/partial coverage, fallback, conflicts, calls and latency, human review volume. Candidate must pass applicable risk gates and safety challenge tests, not regress critical quality or exceed predefined allowed noncritical regression (default zero observed regression on fixed safety-critical test set; practical noncritical tolerance set before evaluation), and demonstrate a measurable benefit. Require human approval, record versions, rationale and evidence; atomic release/disable/rollback; no automatic publication or modification of historical decisions. Rule generation only uses approved development data.
- Q60 `continuous-evaluation`: AI Evaluation dashboard exposes dataset/version, provider/model, prompt/registry/ruleset, per-task confusion matrix, case-level results, coverage and uncertainty, drilldown to authorized evidence, high-confidence/exclusion/review samples, rule matches and false positives, calls per 100 candidate emails or cases (explicit denominator), p50/p95 latency, failures, review load and backlog. Suggested sampling cadence weekly in pilot; drift, severe errors, data gaps and abnormal failure or review backlog trigger alerts, affected automation freeze/fallback, and human-approved revalidation/rollback. No cost reduction by silently skipping review, excluding uncertain mail or sacrificing recall. No staff scoring.
- Q61 `progressive-activation`: use live personal-mailbox POC/MVP for functional and representative real-data quality validation; distinguish internal shadow decisions from production activation. Begin all formal effects in isolated Shadow; suggest at least two weeks representative Shadow operation and sufficient independent evidence (time alone never passes); then human approval of one operation/system scope at a time after applicable gates, authorized data/runtime/identity/operational controls and rollback readiness. Permit only eligible internal MailOps auto-create/assignment and conservative unique link/no-case decisions; no new external notifications or Outlook mutations without separate approval and existing scope. Expand only with new evidence; revert to manual/Shadow on regression. Insufficient production-grade evidence does not prevent live POC/MVP delivery but prohibits claiming verified production quality or activating unqualified production automation.

## Closure and remaining validation

Q55–Q61 已確認；本票以設計決策結案，不表示已完成 Benchmark、已取得公司核准、已達品質門檻或已啟用正式自動化。Live POC/MVP 功能驗收、真實案例品質評估與 Production 自動化啟用門檻分開。保留原提案數值作規劃基準，具體驗收測試配置及正式啟用仍須經適用授權、實測與人類核准。實際 POC／正式樣本、資料權限、provider 實測、環境與營運條件由 [既有平台、授權與資安限制](02-platform-and-policy.md)、[MailOps 獨立部署與上線條件](07-platform-selection.md) 及 [驗收標準與 MVP 範圍](08-acceptance.md) 接續處理。

## Live-first 修訂

- Benchmark 直接來自個人 Outlook 的真實相關郵件及日常 Verified Annotation；保留同案件/對話分組隔離、決策時點重播與資料集版本化，不需先造大型 offline fixtures。
- 公開真實資料集（見[候選清單](../research/live-data-datasets.md)）只用於快速預檢，與本部門評估分開。公開標籤不可直接當作本部門 System Registry/Owner 的標準答案。
- 200 組、60/20/20、兩週 Shadow、95% 信賴區間及原各項品質百分比保留為規劃／正式自動化證據基準；不是 Live POC/MVP 開始或交付的硬前置。依真實樣本逐步累積；安全性及正式自動化門檻不放寬。
- 原先 synthetic-first 的階段敘述已被 [Reality-first & Live-first 修訂](02-platform-and-policy.md#reality-first--live-first-修訂2026-12-08) 取代。
