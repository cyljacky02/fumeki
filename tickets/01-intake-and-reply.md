# 郵件入口與回覆邊界

標籤：`wayfinder:grilling`
狀態：closed（POC 收發邊界已確認；正式信箱、歷史匯入另案）
上層：[Wayfinder Map](../MAP.md)

## Question

要以共用信箱、現有部門郵件群組加核准的複製規則，或指定信箱同步，作為收發的觀測邊界？服務部與負責人可接受的流程變更幅度為何？確認原信、回信、轉寄、私下回覆、附件及歷史資料的可見範圍。

## Blocked by

無（可開始）

## Round 1 使用者已確認

- 現有入口是 Distribution List；負責人維持 Outlook 回覆。
- 自建內部 Web App 為偏好；M365 / Power Platform 可用。
- System / Owner Mapping 明確；使用者已在 Graph Explorer 登入並讀取公司郵件。

## Round 2 候選決策（未確認）

- 新增專用 Shared Mailbox 作為 Distribution List 成員；既有收件人不變。需 IT 確認群組種類、成員調整與信箱建立。
- 若要維持個人寄件身份，評估經 IT 與資安核准的狹義 Exchange mail flow rules，涵蓋服務部與負責人的雙向相關郵件；不能將所有私人信件複製。若只靠 Reply All / CC，回覆可能不可見。替代是使用 Outlook 以共用信箱身份回覆並啟用 Sent Items 副本。
- 若可觀測邊界不完整，使用「尚未觀測到回覆」，不宣稱未回覆。
- 正式同步以 app-only、限定追蹤信箱的 Exchange Application RBAC 為候選，避免 Entra ID 同時授予全組織 Mail.Read。初期同步讀取權限與日後派工通知寄送權限分開。
- 以新信試點為預設候選；歷史回填需獨立核准來源及時間範圍。

## 官方技術佐證

- [Distribution group 支援 SharedMailbox 成員](https://learn.microsoft.com/en-us/Exchange/recipients-in-exchange-online/manage-distribution-groups/manage-distribution-groups)
- [Exchange mail flow actions](https://learn.microsoft.com/en-us/exchange/security-and-compliance/mail-flow-rules/mail-flow-rule-actions) 與 [conditions and exceptions](https://learn.microsoft.com/en-us/exchange/security-and-compliance/mail-flow-rules/conditions-and-exceptions)
- [Graph delegated 與 app-only](https://learn.microsoft.com/en-us/graph/auth/auth-concepts)
- [Exchange Application RBAC（權限相加與 scope）](https://learn.microsoft.com/en-us/exchange/permissions-exo/application-rbac)
- [Message delta query（每 folder 增量同步）](https://learn.microsoft.com/en-us/graph/api/message-delta)

## 未決與下一步

1. IT 是否允許新增追蹤 Shared Mailbox 並加入既有 DL？
2. 負責人是否需以個人地址寄出，還是可使用 Outlook 的共用信箱寄件身份？若保留個人地址，是否接受由 IT 核准的狹義雙向副本規則？
3. MVP 從上線日起追蹤新信，或需回填已開啟的歷史案件？

未取得實際租戶設定、Graph app-only 授權或信件樣本，未建立公司信箱、規則或修改郵件。

## Resolution — Round 2

- 部門 DL 的郵件原已送達每位部門成員個人信箱；同仁以個人 Outlook 回覆並 CC 部門 DL。派工只指指定工作卡責任人，不重新寄送原信。
- POC 使用使用者自己的公司 Outlook 作為唯一觀測來源，經核准的 delegated read access；不修改原信、不自動寄信。同步收到的群組郵件與本人已寄郵件，限合法範圍。Graph Explorer 讀信成功不等於自建應用已授權。
- Production 目標為向 IT 申請獨立追蹤信箱；Shared Mailbox 或其他類型、是否加入 DL、核准的 mail flow rule、app-only 權限均未確認。
- 回覆若未寄給 DL 且未出現在 POC 信箱，不能宣稱已被完整追蹤；用「尚未觀測到回覆」。
- 歷史回填未決，POC/MVP 採現有個人信箱的相關歷史郵件與新信，日期/資料夾範圍可設定，不執行無界限全量匯入。正式追蹤信箱歷史回填另於上線前核准。
- 使用者新增 Aigile 為長期整合目標。

## Live-first 修訂

POC 與 MVP 使用同一現有個人 Outlook 作為主要真實來源，持續 Live 同步，不等待專用追蹤信箱或正式產品上線審批。遵守現有存取權限及用途。見 [Reality-first & Live-first 修訂](02-platform-and-policy.md#reality-first--live-first-修訂2026-12-08)。
