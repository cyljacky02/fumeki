# Aigile 整合契約及權限可行性

標籤：`wayfinder:research`
狀態：closed / deferred（移出本次獨立產品規劃範圍；保留初步研究）
上層：[Wayfinder Map](../MAP.md)

## Question

Aigile 的既有 Card API、身份與權限、專案狀態和生命週期可以支援哪些 MailOps 操作？Sidecar 和原生模組的界面如何分割，如何讓自動建卡、指派、回覆紀錄和人類結案保持一致、不繞過存取控制？

## Blocked by

無（可開始；Production 權限須依政策決策確認）

## Preliminary evidence (main, 2026-12-08)

- [README](https://github.com/cyljacky02/aigile-oss/blob/main/README.md)：已有工作卡、專案、看板、通知、成員；Node、SQLite、PostgreSQL 部署選項。
- [API Reference §3.10](https://github.com/cyljacky02/aigile-oss/blob/main/docs/api-reference.md#310-工作卡片-apicards)：POST /api/cards 支援 requestId、project、ownerId 等；PATCH 支援 version；GET /api/cards?since 支援增量；訊息可帶 cardId；卡片關聯訊息至多 50 則。
- [src/cards.js](https://github.com/cyljacky02/aigile-oss/blob/main/src/cards.js)：AI 不能指定其他人為 owner（ASSIGN_OTHERS）；只能修改自己負責的卡（NOT_CARD_OWNER），人類可核准建卡建議；自動派工需要合法且限定權限的整合身分。requestId 依 created_by 查找，不取代郵件案件業務去重。
- [GLOSSARY](https://github.com/cyljacky02/aigile-oss/blob/main/GLOSSARY.md)：狀態類別為流程語意，負責人不同於認領者；專案/工作區隔離。
- 舊候選（Round 4 已取代）：由 Aigile 掌管卡片狀態、負責人、結案。獨立 MailOps 必須能管理自身案件；未來若接入，再決定欄位權威與同步衝突。
- Round 3 確認採 Sidecar，以現有 API 人類核准建卡建議，或本地 dry-run。不得以 AI token 繞過權限。

## Unresolved

確認實際部署版本、服務身份策略、永久卡片關聯鍵（卡號可改，舊號有 alias）、版本衝突與冪等、資料保留與存取權限、結案後來信及自動封存行為。驗證後再決定整合方式。


## Scope update — Round 4

使用者確認獨立 MailOps 產品優先，完成與驗證之後再選擇是否接入 Aigile。本 ticket 不再阻塞 POC、正式產品或驗收；實際 Aigile API 執行、服務身份與雙向同步屬未來獨立整合規劃。當前只需維持外部整合邊界，不修改 Aigile repo。非技術可行性已驗證的結論。
