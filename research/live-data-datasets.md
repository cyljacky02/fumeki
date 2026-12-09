# Reality-first 公開資料集候選

查核日：2026-12-08。此清單僅供選配的快速前置驗證，不是新增決策票或 POC/MVP 依賴。未下載／檢視資料內容、未執行 benchmark；使用前核對來源使用條款、隱私及適用用途。

| 資料集及原始來源 | 來源事實 | 適用 | 限制 |
|---|---|---|---|
| [Classification of IT Support Tickets](https://zenodo.org/records/7648117) | 2,229 筆真實 IT 支援單、7 類，三位 IT 人員分類；作者報告已去除個資及敏感資訊；提供 train/test CSV，資料集下載頁共 1.2 MB | AI 分類、結構化輸出、Benchmark 管線預檢；首選 | 非完整郵件串，分類與本部門 System/Owner 不相同；不能驗證 Outlook sync 或公司 SLA |
| [CMU Email Threading datasets](https://www.cs.cmu.edu/~einat/datasets.html) | Enron 衍生郵件關聯研究資料及正確答案，提供 threading corpora/datasets | 郵件關聯候選、跨對話評估快速預檢 | 歷史郵件，非當前 Graph ID/Delta 行為；仍須注意隱私及資料條款 |
| [Enron Email Dataset](https://www.cs.cmu.edu/~enron/) | 約 50 萬真實郵件、約 150 名使用者、2015 版約 1.7 GB，無附件；來源提醒注意隱私與資料完整性 | 真實郵件結構、收件人與主旨、去重及初步關聯；必要時取少量 | 大型、未全面去識別、非支援工單標註；不優先整批匯入，不能代表部門真實資料 |

建議：只在有直接價值時用既有 CSV 或小批量郵件做一次快速預檢；不為公開資料集建立複雜轉換工具。實際 Graph 連線與同步可靠性必須用現有個人 Outlook 的允許範圍實測；實際分類、責任人、SLA、有效回覆及 EDE 品質需以本部門真實案例及 Verified Annotation 衡量。公共資料集指標與部門指標分開。未取得使用權或不適用則略過，不延遲 Live POC/MVP。
