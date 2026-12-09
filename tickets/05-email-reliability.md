# 郵件同步可靠性與關聯策略

標籤：`wayfinder:research`
狀態：closed（Round 14 使用者確認；規劃結案，Live 實測待執行）
上層：[Wayfinder Map](../MAP.md)

## Question

依核准的收發邊界查證可用的觸發、定期同步與補抓、郵件唯一識別、對話識別、In-Reply-To / References 及 Ticket ID；設計測試案例，判斷是否能辨識改標題、重複副本、轉寄與私下回覆。不得將無法觀測的回覆視作未回覆。

## Blocked by

- [郵件入口與回覆邊界](01-intake-and-reply.md)
- [既有平台、授權與資安限制](02-platform-and-policy.md)
- [案件定義及狀態語意](03-ticket-boundary.md)


## Round 7 update

須為郵件關聯保留每次 AI/規則判斷及人工連結、解除、案件合併或拆分紀錄；一封信可提供多案件證據，不以 conversationId 強制一對一。語意關聯的安全門檻與人工操作見 [人工案件整理與標註流程](13-human-review.md)。技術可靠性與真實郵件授權仍待驗證。


## Round 9 public-document verification (2026-12-08)

- [Message delta query](https://learn.microsoft.com/en-us/graph/delta-query-messages)：每資料夾維護獨立 checkpoint；跟隨完整 opaque nextLink/deltaLink。有限日期 filter 最高 5,000 封，不可據此宣稱全量完整，超量需以可驗證的分頁補抓及不截斷的同步基線處理。
- [Delta overview](https://learn.microsoft.com/en-us/graph/delta-query-overview)：同一變更可能重播，token 可能失效或 410；按來源重新建立同步基線，並保留缺口/復原狀態。不能宣稱能找回已永久刪除且從未讀到的郵件。
- [Immutable IDs](https://learn.microsoft.com/en-us/graph/outlook-immutable-id)：使用 Prefer: IdType="ImmutableId"；同一信箱內資料夾移動通常不變，跨信箱（含 archive mailbox）及匯出再匯入例外。mailbox identity + immutable ID 作觀測副本 key；跨信箱以 internetMessageId 與其他證據輔助判斷，保留副本來源，不能單憑相同 subject 合併案件。
- [Message resource](https://learn.microsoft.com/en-us/graph/api/resources/message)：conversationId、internetMessageId、internetMessageHeaders、uniqueBody 等可作關聯證據，非案件唯一鍵。已知案件連結優先，歧義人工審核；只處理核准範圍。
- [Lifecycle notifications](https://learn.microsoft.com/en-us/graph/change-notifications-lifecycle-events)：Webhook 可能漏事件、訂閱失效；正式若採用仍需 delta / resync，不是可靠性的唯一來源。

候選實作：交易內持久化郵件事件、必要處理任務及下一頁 checkpoint，處理工作與收信解耦；持久化重試、去重、同步缺口、對帳和資料夾新增/移動處理。Outlook 移除事件不等同案件結案；資料保存或刪除依政策。實際 Graph 租戶、信箱及停機補抓測試未執行。使用者決策見 [郵件同步行為與觀測邊界](15-sync-policy.md)。


## Round 13 update

[既有平台、授權與資安限制](02-platform-and-policy.md) 已完成條件式規劃決策，本票前置規劃阻擋已解除。以個人信箱 delegated 唯讀及正式專用追蹤信箱 scoped app-only 為候選授權架構，遵守限定觀測範圍、歷史回填獨立核准及按需附件政策。Round 14 可進行公開技術查核與 Live 個人 Outlook 測試設計；現有存取與用途限制仍適用，不以公開文件推論實測成功。正式追蹤信箱及其歷史匯入另於上線前核准。

## Live-first 修訂（Round 14 前）

優先設計以實際 Graph 個人信箱資料驗證 delta、immutable ID、duplicate、thread/case correlation、checkpoint、漏信對帳與重啟復原。以少量現有歷史郵件起步，再接持續收錄的新信；不為大量自建 fixtures 或完整 Mock Graph 延遲實際串接。無法自然重現的錯誤才做必要的故障注入。公開資料集可補充 threading／分類，但不能驗證租戶 Graph 行為。見 [Reality-first & Live-first 修訂](02-platform-and-policy.md#reality-first--live-first-修訂2026-12-08)。

## Round 14 公開技術研究（2026-12-08）

見 [官方文件查核與實測缺口](../research/round14-email-reliability.md)。此為公開技術研究，不是已完成的 Live 測試。遵循 Reality-first & Live-first：正式企業審批屬 Production，不將大量 mock、公開 dataset 或正式專用信箱作 POC/MVP 前置；操作仍限現有權限及允許用途。

## Resolution — Round 14 使用者確認（2026-12-08）

使用者逐項確認 Q69–Q76，全部接受原提案，無其他補充或變更。以下八項為本票已確認的設計決策。

- Q69 `live-delta-polling`：延續 Round 9。個人 Outlook 選定 Inbox、Sent Items、自訂資料夾；最近 30 天／每 5 分鐘為可調建議預設，手動同步；per-folder delta 包含新增、更新、移除，遞迴列出選定樹狀資料夾，排除 draft 及未選定來源；不同 folder 的 checkpoint 隔離，依現有權限同步；SQLite 持久化與分析解耦，初期不依賴 webhook、Redis 或外部 queue。
- Q70 `bounded-baseline`：快速以 folder list messages 日期窗口分頁收錄相關真實信件（Inbox 收件時間、Sent Items 寄出時間；實測查詢），並建立可驗證 delta baseline。若允許範圍包括整個選定 folder 的必要 metadata，採無日期 filter 的完整 metadata baseline、窗外只作短暫最小化處理，不保存正文或任意擴大歷史資料；與快速 backfill 重疊且冪等，不產生空窗。若範圍限制使無 filter 不可用，採有限日期 delta + 獨立分頁、重疊窗口對帳，顯示涵蓋限制。日期 filter 指南列出 5,000 筆上限，API reference 未重述，不能僅依 deltaLink 宣稱完整；對帳不足時標記缺口。變更觀測範圍需新 baseline，手動補抓不重置 SLA。
- Q71 `layered-identity`：分開 Mailbox Item（tenant/mailbox identity + case-sensitive immutable ID）、Logical Email（internetMessageId + 一致性證據判斷同郵件的副本）與 Mail Case（本地獨立 ID）。同 mailbox move 不新建；相同 Message-ID 但內容/來源矛盾或缺 ID 時保留分開、待確認；內容指紋僅輔助（不當唯一鍵），回覆/轉寄即使內容相似仍為獨立郵件。保留副本來源與可追溯 revision，read/unread 等非業務變更不重複分析。
- Q72 `evidence-first-correlation`：先取已人工確認 link、既有本地/外部 ticket reference（驗證屬於同問題及有效範圍，不要求修改 Outlook）、In-Reply-To/References，再 conversationId、系統、參與者、時間、主旨與語意。可追溯候選及證據；只有確定唯一、無衝突且符合 Round 7/12 Policy 的回覆才可自動關聯；跨 thread 語意、多案件歧義、轉寄新問題、closed 重開及既有案件合併走人工審核，不把 thread 強制映射為 case。一封信可連多案件並按問題證據分配；原信後到時重新評估待關聯，不覆寫已確認 link。
- Q73 `atomic-checkpoint`：每 folder 單一同步 writer；一頁的必要來源記錄／變更／收錄或待補抓任務與下一頁 checkpoint 在同一 SQLite transaction，commit 後才認定頁成功。整輪 deltaLink 後才更新完成時間，API/AI 不在交易內。重播/重啟用冪等 key；必要正文未取得仍可提交持久化補抓工作，但不得標記 Evidence Ready；分析任務及案件建立亦具冪等性，非業務欄位變更不重複觸發。禁止假稱網路端 exactly-once；處理程序重啟仍可能重呼叫 AI，但本地業務結果不重複提交。
- Q74 `reconcile-and-recover`：429 Retry-After，缺 header 及暫時 5xx/timeout 用有上限指數退避+jitter；401 嘗試正常續期/重新登入，403 停止該來源並呈現授權問題，410/syncStateNotFound 重建該 folder baseline。每天一次及手動日期範圍 ID 對帳（頻率可調）、重疊重抓、保留舊資料/稽核與缺口。@removed 僅表示離開該 folder，待同 mailbox 其他選定 folder 對帳；不作全域刪除或業務結案，資料保存依政策。未觀測且已不可讀不能保證補回。Dashboard 分開 sync freshness/completeness、processing backlog、observation boundary；缺口未解不得宣稱完整或確定 SLA 違約。
- Q75 `evidence-preserving`：先用 metadata 判斷 scope，候選郵件在允許範圍內取 body/uniqueBody/必要 headers、原始寄收時間及 webLink；保留引用/正文的不同角色、缺失/截斷標誌及證據版本。附件只按需，HTML sanitize、禁載遠端資源、不執行郵件指令；Codex 只取必要證據、無 Graph 權限；正文不足時標記待補抓/人工審核。新正文或證據才重評，保留先前決策。SLA 以原始可證實事件時間計算，獨立 observed/processed timestamps。
- Q76 `live-first-verification`：實際現有個人信箱與持續新信為主要驗收來源。從少量已存在相關郵件驗證 list/delta、Inbox/Sent/選定 folder、ID/回覆/轉寄；對帳以獨立列舉之 ID 集合與缺口為準；重啟後再同步、分析中斷、跨 folder move/duplicate、變更主旨、同 thread 多問題、跨 thread 同問題、原信後到、私下回覆不可見、附件不足及 read/unread。選擇自然已有案例，不能自然重現的故障才少量注入（例如 429、410、transaction 中止）；不要求發測試信或變更正式郵件。公開資料集僅可選預檢，MVP 實測證據優先。記錄實際資料範圍、樣本、錯誤及修正，不以 mock 結果代替 Live。

上述設計方向已確認；30 天、5 分鐘、每日對帳為可調起點，非實測結果或硬性驗收數值。真實租戶的欄位、容量、實際同步完整性與關聯品質仍待 Live POC/MVP 驗證。

### 結案邊界及後續依賴

- 本票結案解除 [MailOps 獨立部署與上線條件](07-platform-selection.md) 的最後一項規劃阻擋。Round 15 需繼承 per-folder checkpoint、持久化工作與原子交易、分層 ID、可恢復同步及獨立 AI 處理的契約。
- [驗收標準與 MVP 範圍](08-acceptance.md) 依本票的 Live 測試案例驗收；具體樣本與通過條件於 Round 16 決定。
- Reality-first & Live-first 維持：現有個人 Outlook 真實相關郵件為 POC/MVP 主線；正式公司產品上線審批及專用信箱留至 Production。現有權限與允許用途仍適用。
- 未實際讀取 Outlook、執行 Codex 或修改公司系統；公開文件研究不等同實測。
