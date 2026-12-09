# Round 13 Research — 既有平台、授權與資安限制

查核日：2026-12-08。研究來源為本地 Wayfinder 已確認決策、可用內部搜尋及以下官方文件；不是租戶管理員的核准紀錄。

## 已知現況與證據缺口

依 [地圖](https://github.com/cyljacky02/fumeki/issues/1)、[郵件入口與回覆邊界](https://github.com/cyljacky02/fumeki/issues/3)、[AI Runtime 與決策模型](https://github.com/cyljacky02/fumeki/issues/13)：M365/Power Platform、部門 DL、個人 Outlook、System/Owner Mapping 已有；使用者曾以 Graph Explorer 讀取郵件；公司現有 Codex，未開放一般 LLM API。這些是歷次使用者確認，不是本次租戶實測。ChatGPT Pages 與 GitHub 可用搜尋未找到可證明公司政策的相關資料；無法確認實際 ITSM、Exchange Online/hybrid 設定、M365 SKU、Power Platform DLP/授權、Entra 應用 consent、Codex workspace 方案/角色/自動化權限、資料分類及保存規範。未知不代表禁止或已允許。未查閱真實信件，未存取管理中心或變更設定。

## 官方文件查核

- [Graph permissions](https://learn.microsoft.com/en-us/graph/permissions-reference)：delegated Mail.Read 讀登入者郵件；Mail.ReadBasic 不含正文、預覽、附件或延伸屬性；Mail.Read.Shared 擴及使用者可存取的共用信箱。Mail.ReadWrite、Mail.Send 與 read 權限分開。不需 admin consent 的 delegated scope 仍受 [Entra user consent policy](https://learn.microsoft.com/en-us/entra/identity/enterprise-apps/configure-user-consent) 約束。Mail.Read 不是 folder-level 授權；本地過濾不等於 Graph 授權限制。
- [Exchange Application RBAC](https://learn.microsoft.com/en-us/exchange/permissions-exo/application-rbac)：可使用具資源 scope 的 Application Mail.Read；Entra 與 Exchange 授權是聯集，須排除未限定的 Mail.Read 或其他擴權來源；Test-ServicePrincipalAuthorization 僅驗證 Exchange RBAC，應由 IT 檢查所有有效 grants 並以測試信箱做實際正反授權驗證。權限變更可能有快取延遲。
- [Shared mailbox](https://learn.microsoft.com/en-us/microsoft-365/admin/email/about-shared-mailboxes)：一般 50 GB 內無獨立信箱 license；存取者、容量、封存、litigation hold、進階 retention 等可能需相應授權。非證明本公司可新增。[Distribution lists](https://learn.microsoft.com/en-us/exchange/recipients-in-exchange-online/manage-distribution-groups/manage-distribution-groups) 的群組類型及管理需核實；DL 本身並非每封郵件的持久信箱。[Mail flow rule actions](https://learn.microsoft.com/en-us/exchange/security-and-compliance/mail-flow-rules/mail-flow-rule-actions) 與 [conditions/exceptions](https://learn.microsoft.com/en-us/exchange/security-and-compliance/mail-flow-rules/conditions-and-exceptions) 提供條件化路由能力，任何額外副本規則須經 IT 核准與測試，不可保證所有回覆可觀測。
- [Power Platform licensing FAQ](https://learn.microsoft.com/en-us/power-platform/admin/powerapps-flow-licensing-faq)：premium/custom connector 與 on-premises gateway 可能需要獨立授權；[data policies](https://learn.microsoft.com/en-us/power-platform/admin/wp-data-loss-prevention) 允許管理 connector 使用。現有 M365/Power Platform 不證明所有流程有權運行。
- [Codex non-interactive mode](https://learn.chatgpt.com/docs/non-interactive-mode)：codex exec 支援結構化結果、JSON Schema、stdin、ephemeral 本地 session；ephemeral 不保證服務端零保留。[Authentication](https://learn.chatgpt.com/docs/auth)：ChatGPT workspace 登入及 API key 的授權與資料政策不同；CLI 可使用快取登入，應選核准身份並保護 credential。[Access tokens](https://learn.chatgpt.com/docs/enterprise/access-tokens)：官方列 Business/Enterprise workspace 的 Codex access token，受角色與管理設定控制、綁定建立者及 workspace；僅用於受信任的 Codex CLI/app-server automation，非一般 LLM API key。公司是否可用仍未知，不能擷取或共享個人登入憑證繞過控管。
- [OpenAI enterprise privacy](https://openai.com/enterprise-privacy/)：適用商務產品預設不使用業務資料訓練；不同方案的保存與資料控制有差異。不能推論零留存、本機推論、特定資料區域或公司允許傳送客訴資料。實際合同、workspace、內容與輸出保存、資料跨境、網路及費用限額需核准。

## 待公司核准的證據清單

| Owner（角色，未指定人員） | 所需證據 | 未取得時 |
|---|---|---|
| Entra/Exchange IT | tenant 類型、專案 app、delegated scope/consent、指定信箱與資料夾/日期、MFA/Conditional Access、正式 scoped app-only 正反測試 | Production scoped app-only 不啟用；POC/MVP 先驗證現有 delegated 權限，實際拒絕則停用該操作 |
| Exchange / 業務 Owner | DL 類型、專用追蹤信箱、成員與 CC 規則、歷史匯入及附件範圍、例外及保存 | 無專用信箱正式同步；個人信箱 Live POC/MVP 仍為主線，標示觀測缺口 |
| AI workspace admin / 資安 | Codex 允許用途、身份、可信 runner、資料分類、配額、保存/區域、無人值守與撤銷政策 | 正式 runner 不啟用；優先現有允許的 Codex，禁止傳送不允許的資料，該案例保留待審 |
| 資料 Owner / 資安 | SQLite、原信、附件、模型輸出、標註集、log/backup/export 的分類、存取、保存、銷毀、事件處理、核准環境 | 正式保存與傳輸政策待核准；現有用途與資料限制仍適用，不允許的操作不執行 |
| Power Platform / ITSM Owner | 產品清單、SKU、connector/DLP 與選配整合授權 | 不做選配整合，不阻塞獨立 POC |
| 業務／IT／資安 | 操作、角色、通知、備份、回退及部署核准與可追溯測試證據 | 維持 Live Shadow POC/MVP，不啟用正式副作用 |

結論：公開技術能力已查證；公司內部授權未查證，實際存取與正式啟用不得視為通過。依使用者後續修訂，Live POC/MVP 優先使用既有個人信箱及現有可用 Codex；正式公司上線審批保留為 Production gate。遵守現有權限與用途，不視為已核准。使用者已確認條件式規劃方向；正式決策見[既有平台、授權與資安限制](https://github.com/cyljacky02/fumeki/issues/4)。上述待核准證據仍未取得。

## 使用者追加確認 — Reality-first & Live-first

原研究的公開技術事實、公司核准證據缺口保持不變。正式審批的規劃時點依[修訂決策](https://github.com/cyljacky02/fumeki/issues/4)更新：不以 Production 核准阻塞 POC/MVP；現有個人信箱是真實資料主線。公開資料集候選見[研究補充](live-data-datasets.md)。
