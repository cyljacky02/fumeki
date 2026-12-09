# 郵件同步行為與觀測邊界

標籤：`wayfinder:grilling`
狀態：closed（Round 9 使用者確認，實作與授權另案）
上層：[Wayfinder Map](../MAP.md)

## Question

在個人 Outlook Shadow POC 與未來獨立追蹤信箱之間，如何確定匯入範圍、同步及復原行為、附件處理與同步健康呈現，既降低漏信與漏追蹤風險，又限制非必要的個人資料存取？

## Blocked by

- [郵件入口與回覆邊界](01-intake-and-reply.md)（POC 已確認）
- [案件定義及狀態語意](03-ticket-boundary.md)（核心已確認）

POC 設計決策可開始；真實資料的授權與技術驗證仍受 [既有平台、授權與資安限制](02-platform-and-policy.md) 及 [郵件同步可靠性與關聯策略](05-email-reliability.md) 約束。

## Round 9 decisions requested (proposals, not confirmed)

- Q37：歷史匯入範圍可設定（建議試點最近 30 天與手動補抓未結案案件），或只收新信，或使用現有權限內的指定真實郵件樣本。避免無界限全量個人信箱回填；超過日期 filter API 限制時須分頁補抓並對帳。
- Q38：限定核准的 Inbox、Sent Items 與相關自訂資料夾；在 UI 顯示選定範圍及變更，必要時提醒新增資料夾；不任意掃描全個人信箱、不改動 Outlook。
- Q39：可設定輪詢（建議預設 5 分鐘）+ Delta Query + 持久化 checkpoint + 定期對帳及手動補抓；初期不需要 Webhook；收信與處理佇列解耦，失敗可恢復，token 過期重建基線並標示缺口。
- Q40：POC 預設只保存附件必要 metadata；需分析時才經授權讀取與擷取內容，禁止自動執行附件或遠端資源；未讀附件若是案件必要證據，標示資料不足並人工審核。附件與郵件正文的留存/刪除另依政策。
- Q41：同步健康狀態及處理狀態分離；若無可觀測證據則顯示「尚未觀測到回覆」，若同步落後/失敗顯示「資料可能不完整」，避免誤判為未回覆。保留真實回覆時間及提醒不確定性，不默默重置 SLA；正式提醒規則另案。

## Related decisions

- [郵件同步可靠性與關聯策略](05-email-reliability.md)
- [人工案件整理與標註流程](13-human-review.md)
- [SLA、提醒與管理指標](06-sla-and-insights.md)

不預設私人回覆可見、不保證未進入追蹤信箱的信件能找回。Graph Explorer 已讀取不等同本應用或 Codex 可合法使用該資料。

## Resolution (Round 9)

使用者確認 Q37 configurable、Q38 configurable、Q39 delta-poll、Q40 on-demand、Q41 observable。

- 歷史郵件：可設定核准日期範圍與手動補抓；30 天只是建議初始值，不是硬限制。
- 資料夾：可設定經核准的 Inbox、Sent Items、自訂資料夾；不代表授權全個人信箱。
- 同步：定期 Delta Poll、每資料夾持久化進度、定期對帳、手動補抓；5 分鐘為候選預設。收信與 AI 處理解耦，重試冪等；遇失效 token/缺口，復原並顯示不確定性。
- 附件：預設必要 metadata，依需求及授權讀取分析；必要證據未讀時不得無條件自動判定。
- 可觀測性：同步健康、AI/規則處理健康、觀測邊界獨立呈現；尚未觀測到回覆不等同未回覆。不得將來源刪除、同步延遲或處理失敗當作結案或已完成回覆。

此決策不代表公司授權、Graph 租戶或故障恢復驗證已完成。實作技術研究仍由 [郵件同步可靠性與關聯策略](05-email-reliability.md) 追蹤。

## Live-first 修訂

現有個人 Outlook 的相關歷史資料及持續新信是 POC/MVP 預設驗證來源；以實際 Graph 行為驗證同步、checkpoint、補抓、附件與觀測缺口。30 天及 5 分鐘仍為建議預設。正式追蹤信箱、Mail Flow Rules 與 Production 核准另案。見 [Reality-first & Live-first 修訂](02-platform-and-policy.md#reality-first--live-first-修訂2026-12-08)。

## Round 14 技術決策

[郵件同步可靠性與關聯策略](05-email-reliability.md) 已結案，確認 Q69–Q76 的具體方案。原 Round 9 同步政策維持；實作及 Live 實測依該票。
