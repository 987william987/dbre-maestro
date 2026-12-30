# UI 設計規範

> 文件定位：這是 DBRE Maestro 的 UI 目標設計與持續演進方向，不是現有頁面功能清單。實作新頁面或整理既有介面時應以此作為視覺與互動參考；尚未出現在程式碼中的元件或互動代表待逐步落地的目標態。
>
> 參考來源：[Shadcnblocks Admin Kit](https://www.shadcnblocks.com/admin-dashboard)（[Live Demo](https://shadcnblocks-admin.vercel.app/)）
> 本專案技術基礎：React 18 + Vite + Tailwind CSS 3 + TypeScript + react-router-dom
> （參考範例原為 Next.js + Tailwind 4；本文件已對應本專案 stack。shadcn/ui 以 Vite 方式引入，目前 lucide-react / clsx / tailwind-merge 已具備，Radix 元件與 Recharts 視需要再加）

---

## 1. 整體風格

- **極簡單色（Monochrome）**：以黑、白、灰為主色調，圖表也以深淺灰階呈現，僅在語意處使用彩色。
- **卡片式版面**：淺灰頁面背景（`bg-muted/40`）+ 白色卡片，圓角 `rounded-xl`，細邊框 `border`，無陰影或極淡陰影。
- **大量留白**：卡片內 padding 充足（`p-6`），區塊間距 `gap-4`～`gap-6`。
- **語意色僅兩種**：綠色 = 正向趨勢（+27.9%），紅色 = 負向趨勢（-13.7%）與通知 badge。
- **支援明暗模式與色彩主題**：CSS variables 驅動；Light／Dark／System 與 Default／Ocean／Forest／Amber／Amethyst 分別選擇並可任意組合。
- **支援三種介面語言**：English、繁體中文、簡體中文使用相同資訊架構與操作流程，不因語言建立另一套頁面。

## 2. 版面結構（App Shell）

```
┌──────────┬──────────────────────────────────────────────┐
│          │ Topbar：☰ | App 名稱      🔍⌘K 🔔 ☀️ 主題選擇 │
│ Sidebar  ├──────────────────────────────────────────────┤
│ (256px,  │ Breadcrumb：Kit / Products / Product List    │
│ 可收合)  ├──────────────────────────────────────────────┤
│          │ 主內容區（獨立捲動容器、max-width 置中）       │
│ 群組導覽 │   卡片網格 / 表格 / 表單（頁面不另放標題）     │
│ 底部用戶 │                                              │
└──────────┴──────────────────────────────────────────────┘
```

### 2.1 Sidebar（左側欄）
- 寬約 256px，可收合為 icon-only 模式（shadcn `Sidebar` 元件，`collapsible="icon"`）。
- **頂部**：workspace/team switcher（logo + 名稱 + 副標 + 上下箭頭）。
- **中段**：依領域分群（範例為 `Ecommerce`、`Project Management`；本專案可對應資料庫治理的功能群組），群組標籤為小型 muted 文字。
- 導覽項目：icon + 文字 + 右側 chevron（可展開子選單）；子選單以左側豎線縮排呈現；當前頁高亮（淺灰底）。
- **底部**：使用者卡片（avatar + 名稱 + email + 選單）。

### 2.2 Topbar（頂部欄）
- 左：sidebar 收合鈕 + 目前 App 名稱。
- 右：全域搜尋（觸發 `⌘K` Command Palette）、通知鈴鐺（紅色數字 badge）、語言選單、Light／Dark／System 模式選單、色票主題選擇器。

### 2.3 第二層工具列
- Breadcrumb（目前路徑）+ 頁面內搜尋框（"Search pages or run commands"）。

## 3. 頁面模式（Page Patterns）

### 3.1 Dashboard（總覽頁）
1. **KPI Stat Row**：4 格等寬統計卡（以分隔線相隔、共用一張卡片）。每格：icon + 指標名稱（muted）→ 前期數值（小字 muted）→ **大號粗體數值**（text-3xl/4xl font-bold）→ 趨勢箭頭 + 百分比（綠/紅）+ "vs last month"。
2. **主圖表列**：2 欄（約 5:4）。卡片標頭 = 方形 icon 容器 + 標題 + 右側 legend；折線/面積圖（本年 vs 去年，黑線 + 灰面積）、水平堆疊長條圖（各通路營收，灰階區分）。
3. **次要卡片列**：3 欄等寬。迷你長條圖、雙線比較圖、donut 圖（中心顯示最大占比 + 右側 legend 列表附百分比）。
4. 圖表使用 Recharts（shadcn `Chart` 包裝，需新增依賴），一律灰階配色、淺色格線、無多餘裝飾。

### 3.2 列表頁（Data Table）
- **頁面標題與說明**（2026-12-17 定案）：頁面名稱只出現在 Shell 的 Breadcrumb，頁面說明放在 Breadcrumb 旁的「?」說明（`AppShell` 的 `PAGE_HELP`），內容區不放 h1、大標題或說明段落。每個 routed page 都要有 `PAGE_HELP` 條目；不在側邊欄的頁面在 `ACCOUNT_PAGE_LABEL_KEYS` 登記名稱。瀏覽器分頁標題由 Shell 依頁面名稱設定。詳情頁可用 h2 顯示「這是哪一筆」（例如連線名稱、工單標題），那是資料名稱，不是頁面標題。
- **外層容器**：`flex min-h-full flex-col gap-3 p-3 sm:p-4`，各頁一致，不另加 `lg:p-6`。
- **主要 CTA**：放在內容區第一列右側，或篩選列右側。樣式用主題色（`bg-brand text-white hover:bg-brand/90`），會跟著色彩主題變；不要寫死 `bg-ink`，否則非預設主題下各頁顏色不一。`bg-ink` 只用在 tooltip 與「已選取」的切換鈕。
- **空狀態**：用 `shared/ui/EmptyBlock`（虛線框加一行說明；表格用預設尺寸，小卡片用 `size="compact"`）。工單列表保留有插圖的專屬空狀態。
- **載入失敗訊息**：放在表格上方，不放在表格或分頁器下面。
- **分頁**：一律用 `shared/ui/Pagination`。
- **表格**：一律用 `shared/ui/DataTable` 的元件（`DataTable`、`DataTableHead`、`DataTableHeaderCell`、`DataTableBody`、`DataTableRow`、`DataTableCell`），不手寫 `<table>`；儲存格的內距、表頭樣式與列分隔線由元件提供。指定了 `min-w-[…]` 時要同時加 `w-full`。多行內容的列要靠上對齊時，在列上加 `[&>td]:align-top`。例外：SQL Editor 管理主控台的結果表是深色終端機樣式，維持手寫。
- **Tabs**：底線式 tab（如 "All products"）。
- **篩選列**：左側搜尋框 + 多個下拉篩選（Category / Supplier / Stock level）；右側 "Manage Table"（欄位顯示設定）。
- **表格**：
  - 表頭淺灰底、欄位可排序（名稱 + 排序箭頭）。可排序與不可排序的欄位名稱用同一種字體與大小寫（不轉全大寫、不加寬字距），只以箭頭與較深的顏色標示目前的排序。資料庫的欄位名、表名等屬於資料，一律照原樣顯示，不做大小寫轉換。
  - **粗細**：層次靠字級與顏色，不靠粗體。11–13px 的文字最多用中等粗細（`font-medium`）；半粗體（`font-semibold`）留給標題元素（h1–h4）、14px 以上的強調，以及 10px 的小標籤；粗體只用於 20px 以上的標題與數字。
  - **選擇資料庫連線的下拉選單**：選項用 `groupConnectionOptions`（`shared/lib/connectionOptions`）依資料庫類型分組，類型是分組標題，不要寫成名稱後面的括號。`DropdownSelect` 的分組標題顯示數量並可收合；選項超過 30 個時分組預設收合（含目前選取項的那一組除外），搜尋時展開。
  - **主題色與其上的文字**：主要按鈕、選中的分頁用 `bg-brand text-brand-fg`，不要寫 `text-white`。預設主題在深色模式下主題色是近白色，`brand-fg` 會跟著變成深色；彩色主題兩種模式都是白字。
  - **語意色**：`text-success`、`text-warning`、`text-danger` 在白底與各自的淺色底上都達 4.5:1。紅底按鈕在深色模式用深色字（`bg-danger text-white dark:text-zinc-950`）。
  - **圓角分兩級**：控制項（按鈕、輸入框、下拉）8px（`rounded-lg`）；卡片、面板、對話框 12px（`rounded-xl`／`rounded-card`）。6px（`rounded-md`）只留給高度 28px 以下的小元件。
  - **邊框顏色**：沒有另外指定顏色的邊框一律是主題的 `--border`。
  - **文字的灰階與對比**：表頭、欄位標籤、說明文字用 `text-muted`（淺色與深色在白底與淺灰底上都達 4.5:1）；表頭為 12px、中等粗細。`text-faint` 只用於輸入框的提示文字與裝飾，不用於任何需要閱讀的文字。疊在色塊上的白字（例如通知數字標記）用固定的深色底，不跟著主題的淺色警示色。
  - **文字不轉全大寫**：表頭、欄位標籤、區塊標題都照文字原本的大小寫顯示，不用 `uppercase` 與加寬字距（英文介面會變成另一種標題樣式，也會撐寬版面）。例外只有本身就是縮寫或代碼的內容：類型縮寫（DML、DDL）、資料庫類型、狀態標籤、頭像縮寫。
  - 儲存格模式：縮圖 + 名稱（粗體）、等寬碼（SKU）、灰底 `Badge`（分類）、複合資訊（庫存數 + High/Low 標籤 + 綠色進度條）、金額靠右。
  - 每列尾端 `⋯` DropdownMenu（row actions）。
- 表格下方：分頁器 + 筆數資訊。

### 3.3 表單頁（Create / Edit）
- 標題與說明同 3.2；右側動作列：`Reset`（ghost）、`Save draft`（outline）、`Save Product`（黑色 primary）。
- **兩欄布局**（約 2:1）：
  - 主欄：表單卡片分區（如 "Product Info"），每區有標題 + muted 說明。
  - 側欄：次要設定卡片（如 "Pricing"），sticky 跟隨捲動。
- 欄位規範：label 在上方、placeholder 給範例值（"Shirt, t-shirts, etc."）、欄位下方輔助說明用 muted 小字；相關欄位並排（SKU / Barcode）；金額欄位前綴幣別。
- 圖片上傳：虛線框預覽區 + "Upload image" / "Remove" 文字按鈕 + 規格說明。

### 3.4 右側管理面板（Side Panel）

列表頁的「管理／編輯」從右側滑出面板（使用者、資料庫連線、遮罩規則、慢查詢詳情）。

- **標題只有一行**：面板最上方只放標題（物件名稱，或「建立使用者」這類動作），不在標題上方另加一行說明物件類型的小字。
- **關閉**：關閉鈕、`Esc`、按面板外側三者行為相同，用 `useDismissablePanel`。有未儲存的修改時先問「放棄未儲存的修改？」；`Esc` 只關最上層（確認框開著時關確認框，不關底下的面板）。
- **內容多就分頁**：面板內用分頁切開（例如使用者：基本資料／權限與範圍／登入階段／帳號控制），不要一條長捲軸。
- **儲存列固定在面板底部**：任何分頁都看得到；編輯時沒有差異就停用，並顯示有幾項修改尚未儲存。
- **欄位與動作分開**：欄位的修改按「儲存」才生效；動作（重設 MFA、停用／啟用、刪除）各自跳出確認框、確認後立刻生效，不經過「儲存」。不要做「先標記、再儲存才生效」的動作。
- **多選用勾選表格，不要「目前清單＋可加入清單」**：權限用 `PermissionMatrix`（每個功能一列、每個動作一個勾選框），群組、連線、成員這類「從很多個裡選很多個」用 `PickList`（搜尋、只看已選、固定高度在面板內捲動，一千筆仍可用）。從別處繼承來的項目顯示為已勾並鎖住，附上來源，讓同一張表同時回答「有什麼」和「這裡能改什麼」。
- **確認框**（`ConfirmDialog`）寫出後果，危險操作用 `tone="danger"`。

## 4. 設計 Tokens

| Token | 值（建議） |
|---|---|
| 字體 | Geist / Inter（sans-serif），等寬碼用 mono |
| 頁面背景 | `--background`（近白）/ 內容區 `bg-muted/40` |
| 卡片 | `bg-card` 白、`border`、`rounded-xl` |
| 主要按鈕 | 黑底白字（`bg-primary text-primary-foreground`） |
| 文字層級 | 標題 `font-bold`；說明/標籤 `text-muted-foreground text-sm` |
| 正向/負向 | green-600 / red-600（僅用於趨勢與警示） |
| 圓角 | 卡片 `xl`、按鈕/輸入框 `md`、badge `full` |
| 間距 | 卡片內 `p-6`，網格 `gap-4`～`gap-6` |

新頁面與共用元件必須使用 `bg-page`、`bg-panel`、`bg-panel-soft`、`text-ink`、`text-muted`、`border-border` 等 semantic tokens，不可用固定 neutral 色模擬主要表面。固定色僅保留給有明確語意的狀態色、遮罩、QR code，或刻意常駐深色的工具介面。

色彩主題只調整品牌色、focus、輕量表面與圖表色；success／warning／danger 的語意不可隨主題改變。新增 preset 時必須同時提供 Light 與 Dark tokens，並驗證文字與控制項對比。

## 5. 元件對照（shadcn/ui）

| 用途 | 元件 |
|---|---|
| App Shell | `Sidebar`（collapsible icon）、`Breadcrumb` |
| 全域搜尋 | `Command`（⌘K palette） |
| 統計/圖表 | `Card` + `Chart`（Recharts：Area/Bar/Line/Pie） |
| 列表 | `Table`、`Tabs`、`Badge`、`Progress`、`DropdownMenu`、`Pagination`、`Select`、`Input` |
| 表單 | `Form`（react-hook-form + zod）、`Input`、`Select`、`Textarea`、`Button` |
| 其他 | `Avatar`、`Tooltip`、`Sheet`（行動版 sidebar）、`Sonner`（toast） |
| SQL / 程式碼編輯 | `@uiw/react-codemirror`（已安裝；一般 editor 跟隨 Light／Dark／System，Admin Query Console 為降低執行介面的視覺切換成本，刻意固定使用 one-dark） |

## 6. 互動與響應式

- `⌘K` 開啟 Command Palette（頁面導覽 + 指令）。
- Sidebar 可收合，寬度過場 200ms；行動版改用 `Sheet` 抽屜。過場期間右側內容每格都會重排，所以不要再拉長。
- 顯示模式與色彩主題分別保存；System 跟隨作業系統，且兩者都在 React 啟動前套用，避免初始白閃或色彩跳動。
- 主內容區為獨立捲動容器（topbar / sidebar 固定）。
- 表格在窄螢幕允許橫向捲動或隱藏次要欄位（搭配 Manage Table）。
- 響應式斷點：KPI 4 欄 → 2 欄 → 1 欄；圖表列 2 欄 → 1 欄；表單兩欄 → 單欄。
- **動態**：出現的東西都有簡短的進場動畫，不直接跳出。樣式定義在 `index.css`，新增元件時套用對應的 class：
  - 下拉選單、彈出選單、日期選擇器：`motion-pop`（140ms，淡入並微幅下移）。
  - 遮罩：`motion-overlay`（160ms 淡入）。遮罩內靠右的面板自動滑入（220ms），置中的對話框自動放大淡入（180ms），不用另外加 class。
  - 提示訊息：`motion-toast`。
  - 輸入框、按鈕、連結、表格列的顏色變化一律有 150ms 過場（寫在 base layer，元件自己的 transition class 優先）。
  - 目前只有進場動畫：這些元件關閉時直接卸載，沒有退場動畫。
  - 使用者的系統設定為「減少動態效果」時，以上全部停用。
- 捲軸使用細的樣式（`scrollbar-width: thin`），顏色跟著主題的邊框色。

## 7. 多語系版面與文案

- 固定 UI 文案必須提供 English、繁體中文、簡體中文；系統資料、使用者輸入、SQL、DB identifier 與 tool output 保持原值。
- 中文與英文長度差異不得造成按鈕文字重疊、欄位標籤截斷或 dialog 超出 viewport。固定寬度控制項應保留合理最小寬度，動作列在空間不足時允許換行。
- Icon-only 按鈕的 `aria-label`／tooltip 也屬 UI 文案，必須翻譯；`ID`、`SQL`、`IP`、`SSL` 等通用技術縮寫可保留。
- 狀態顯示可以翻譯，但色彩、狀態判斷、filter value 與 API code 必須以 stable code 為準。
- 語言切換是純顯示狀態變更，不得清除使用者輸入、改變 route、重啟 polling／SSE 或觸發額外 mutation。
- 新頁面完成前至少檢查三語的桌面與行動版：header、tabs、table、form、dialog、dropdown、toast、loading、empty 與 error state。
