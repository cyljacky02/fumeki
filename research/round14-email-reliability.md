# Round 14 — 郵件同步可靠性與關聯策略（公開技術研究）

日期：2026-12-08。決策票：[郵件同步可靠性與關聯策略](../tickets/05-email-reliability.md)。沿用 [郵件同步行為與觀測邊界](../tickets/15-sync-policy.md)、[人工案件整理與標註流程](../tickets/13-human-review.md) 與 [Reality-first & Live-first](../tickets/02-platform-and-policy.md#reality-first--live-first-修訂2026-12-08)。本檔記錄公開文件事實與待實測項；具體設計候選及使用者決策留在決策票。

## 已查核的官方資料

| 主題 | 文件事實及限制 | 一手來源 |
| --- | --- | --- |
| Delta Query | message delta 按 folder 追蹤建立、更新與移除；初始 query 的參數編入 token，後續完整沿用 opaque nextLink/deltaLink，直到 deltaLink 才完成一輪。日期 filter 僅支援 receivedDateTime ge/gt，指南仍列出 5,000 筆上限；API reference 未重述該數值，故保守視為限制，須以租戶實測及對帳驗證，不能以 filter 分頁完畢推論完整。 | [Delta 指南](https://learn.microsoft.com/en-us/graph/delta-query-messages)、[message: delta](https://learn.microsoft.com/en-us/graph/api/message-delta?view=graph-rest-1.0) |
| Folder | list mailFolders 只列直接子層；若有巢狀自訂資料夾需逐層取得，預設不包含 hidden folders。移除 delta 可能是刪除或搬出資料夾；部分移除或讀取狀態事件不受初始日期過濾限制。 | [List mailFolders](https://learn.microsoft.com/en-us/graph/api/user-list-mailfolders?view=graph-rest-1.0)、[message: delta](https://learn.microsoft.com/en-us/graph/api/message-delta?view=graph-rest-1.0) |
| List messages | 可以針對指定 folder 獨立列舉，透過 $select 控制欄位，$top 1–1000，須使用完整 nextLink；過大 payload 可能 504。可用 OData 過濾；日期窗口與 Sent Items 的 sentDateTime 查詢需實測，不能以 count 單獨證明完整性。 | [List messages](https://learn.microsoft.com/en-us/graph/api/user-list-messages?view=graph-rest-1.0) |
| Immutable ID | 每次相關 API request 帶 Prefer: IdType="ImmutableId"；同一 mailbox 內 move 保持 ID，archive mailbox、匯出後重新匯入等可能改變；ID 大小寫敏感。 | [Outlook immutable identifiers](https://learn.microsoft.com/en-us/graph/outlook-immutable-id) |
| 郵件屬性 | message 提供 internetMessageId、conversationId、conversationIndex、changeKey、parentFolderId、sent/receivedDateTime、isDraft、webLink；internetMessageHeaders 與 uniqueBody 需要 $select。uniqueBody 是本封郵件的獨有正文部分，不能保證完美辨識引用文字；可用單封 GET 取得文字 body 或 MIME，但 MIME 僅按需要讀取。 | [Message resource](https://learn.microsoft.com/en-us/graph/api/resources/message?view=graph-rest-1.0)、[Get message](https://learn.microsoft.com/en-us/graph/api/message-get?view=graph-rest-1.0) |
| RFC 回覆證據 | Message-ID 應識別單一版本郵件；In-Reply-To、References 應列相關原信識別，但非保證存在或正確，可能多父節點；回覆關係不等於業務案件關係。 | [RFC 5322 §3.6.4](https://www.rfc-editor.org/rfc/rfc5322.html#section-3.6.4) |
| 重播與復原 | delta 可能重播、順序不可依賴；410 Gone 或 syncStateNotFound 等表示需要新 baseline。Outlook delta token 有效期非固定。重建只能對帳現在仍可觀測的來源，不保證找回未曾收錄且已不可讀的信件。 | [Delta overview](https://learn.microsoft.com/en-us/graph/delta-query-overview) |
| 限流 | 429 依 Retry-After 退避；沒有該 header 時採 exponential backoff，避免立即重試。 | [Graph throttling](https://learn.microsoft.com/en-us/graph/throttling) |
| Delegated 登入 | MSAL 支援 delegated token cache 與續期；offline_access 用於要求 refresh token，不保證永久不需登入，須遵守租戶政策及授權撤銷。 | [Get access on behalf of a user](https://learn.microsoft.com/en-us/graph/auth-v2-user) |
| Webhook | subscriptionRemoved、missed 等生命週期事件可造成通知缺失，仍須 delta/resync；Live POC/MVP 不必優先實作 webhook。 | [Lifecycle notifications](https://learn.microsoft.com/en-us/graph/change-notifications-lifecycle-events) |

## 實測尚待取得的證據

- 現有個人公司 Outlook 的 MailOps delegated token 可用性與實際 scope、選定資料夾及歷史窗口、各 folder 列舉與 delta 可用欄位。
- 代表性 Inbox/Sent Items 郵件的 immutable ID、internetMessageId、conversationId、headers、uniqueBody、時間欄位與 DL/CC 實際格式；不複製不相關正文到研究檔。
- 日期 filter 超量或不完整時的偵測、無日期 filter 的 metadata baseline 是否符合現有用途範圍、分頁對帳及復原。
- 正常持續同步、重啟、搬移及重播；以真實案例檢查跨 thread、同 thread 多問題、轉寄、回覆先到、私下回覆不可見。必要故障才少量注入，不建大型 fixture 系統。
- 實測未執行：本研究未取得或讀取真實郵件、未建立 app、未變更 Outlook、未執行 Codex。公司租戶行為與資料許可不可由公開文件推定。研究直接完成，無獨立研究代理可用；本地 Markdown tracker，不建立遠端分支。

## 決策後續

使用者已確認本研究對應的全部設計選擇，詳見 [郵件同步可靠性與關聯策略 — Resolution](../tickets/05-email-reliability.md#resolution--round-14-使用者確認2026-12-08)。研究中的實測缺口仍未消除，後續以 Live POC/MVP 取得實際證據，不以規劃結案視為測試通過。
