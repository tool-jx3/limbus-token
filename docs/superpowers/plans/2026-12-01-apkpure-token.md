# limbus-token（APKPure 取 token）Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 一個 Go 指令 `limbus-token` 與一個排程 workflow：從 APKPure 的 Android 安裝檔用 HTTP Range 讀出官方 CDN token，驗證後寫進 `status` 分支的 `status.json`。

**Architecture:** 版本 API → 挑最新版 → 把下載網址當成可隨機讀取的檔（Range＋區塊快取）→ `archive/zip` 開兩層 zip 讀出一個小檔 → 從位元組取 token → 對官方 CDN 驗證 → 與既有的 `status.json` 比較後決定寫不寫。每一段是一個小套件，`internal/update` 把它們串起來，CLI 只管旗標與 exit code。

**Tech Stack:** Go 1.26.1，只用標準函式庫；GitHub Actions（`actions/checkout@v5`、`actions/setup-go@v6`）。

**Spec:** `docs/superpowers/specs/2026-12-01-apkpure-token-design.md`

## Global Constraints

- module `github.com/tool-jx3/limbus-token`，`go 1.26.1`，不加任何第三方相依
- exit code：0 成功（沒有變化、或新版本還沒準備好也是 0）、1 使用者錯誤或查不到／驗證不過、2 系統錯誤（網路、檔案）
- 預設值：套件 `com.ProjectMoon.LimbusCompany`；API `https://api.pureapk.com/m/v3/cms/app_version?hl=en-US&package_name=`；API 標頭 `x-cv: 3172501`、`x-sv: 29`、`x-abis: arm64-v8a`、`x-gp: 1`；外層檔 `UnityDataAssetPack.apk`；內層檔 `assets/bin/Data/b7795fcd99db8fe4c8b47c611c67639a`；驗證網址 `https://downloadcommon.limbuscompanycdn.org/{token}/Assets/Resources_moved/Localize/localize_kr.zip`；「還沒準備好」的期限 6 小時
- 不安裝、不執行下載到的東西；單元測試不連外
- 沒驗證過的 token 不寫進檔；日期較舊的 token 不蓋掉較新的
- 文件用臺灣繁體中文；程式碼註解用英文；專案與 Release 名稱不使用「Claude Code」「Anthropic」
- 授權 GPL-3.0
- 每個任務結束前跑 `gofmt -l . && go vet ./... && go test ./...`，三者都要乾淨

## Review Focus

設計沒明說、但實際會遇到的情況；每一條都在所屬任務裡有測試：

1. 下載端不理會 Range、回 200 與整個檔：要報錯，不能把 1.5 GB 讀進來（Task 3）
2. 轉址後的簽名網址中途失效（403）：改用原網址再試一次（Task 3）
3. `status.json` 存在但內容壞掉或是空檔：報錯（exit 2），不能當成「沒有檔」而覆寫（Task 5）
4. token 字串後面緊接著可列印的位元組（字串長度是 4 的倍數、沒有補零）：要照長度欄位取，不能多吃字元（Task 1）
5. API 回應裡某一段缺網址、缺日期或 base64 解不開：略過那一段，其他段照常；全部都壞才是錯誤（Task 2）

---

### Task 1: 專案骨架與 `internal/token`

**Files:**
- Create: `go.mod`、`.gitignore`（`bin/`、`.work/`）、`LICENSE`（從 `../limbus-translate/LICENSE` 複製，GPL-3.0）
- Create: `internal/token/token.go`、`internal/token/token_test.go`

**Interfaces:**
- Produces:
  ```go
  package token
  var ErrNotFound = errors.New("no CDN token in the file")
  var ErrNotOnCDN = errors.New("the CDN does not have this token")
  type Tokens struct{ Token, FToken string }
  func Find(data []byte) (Tokens, error)      // ErrNotFound when there is no l-token
  func Date(token string) (string, bool)      // "l20261126_x…" -> "20261126"
  type Verifier struct {
      HTTP     *http.Client
      Template string // has "{token}"
  }
  func (v Verifier) Verify(ctx context.Context, token string) error
  ```

- [ ] **Step 1: 寫失敗的測試**（`token_test.go`）。用輔助函式 `unityString(s string) []byte`（4 位元組小端長度＋內容＋補零到 4 的倍數）組測試資料。
  - `TestFind`：資料是 `unityString("https://downloadcommon.limbuscompanycdn.org/l20261126_CyAvkL3PNEtM8xcoews6")` 接 `unityString("https://downloadfmod.limbuscompanycdn.org/f20261126_L5cWdTOpjwgakDkvp30w")`，前後各有雜訊 → `Tokens{"l20261126_CyAvkL3PNEtM8xcoews6", "f20261126_L5cWdTOpjwgakDkvp30w"}`
  - `TestFindLengthPrefix`（Review Focus 4）：長度是 4 的倍數的 fmod 網址後面直接接 `"K\x00\x00\x00"` → `FToken` 不含 `K`；l-token 的網址後面接 `"AB"` 且長度欄位正確 → `Token` 不含 `AB`
  - `TestFindWithoutPrefix`：網址前 4 位元組不是合理的長度（例如全是 `0xff`）→ 退回「取到第一個不是 `[A-Za-z0-9_-]` 的位元組為止」，仍得到正確的 token
  - `TestFindNewest`：同一份資料有 `l20261119_…` 與 `l20261126_…` 兩個 → 取日期新的
  - `TestFindNoFmod`：沒有 fmod 網址 → `FToken == ""`、`err == nil`
  - `TestFindNone`：沒有 l-token，或 token 不符合 `^l\d{8}_[A-Za-z0-9_-]{8,40}$` → `errors.Is(err, ErrNotFound)`
  - `TestDate`：`"l20261126_CyAvkL3PNEtM8xcoews6"` → `"20261126", true`；`"x"` → `"", false`
  - `TestVerify`：`httptest` 伺服器對 `/good/…` 回 206、對 `/full/…` 回 200、其他回 404。`Verify` 發 GET 且帶 `Range: bytes=0-0`；206 與 200 回 nil；404 回 `errors.Is(err, ErrNotOnCDN)`；伺服器關掉後回的錯誤不是 `ErrNotOnCDN`；token 不符合上面的樣式時不發請求，回 `ErrNotOnCDN`
- [ ] **Step 2:** `go test ./internal/token/` → 編譯失敗（未定義）
- [ ] **Step 3: 實作。** `Find`：找每個 `download(common|fmod).limbuscompanycdn.org/` 出現處，往前找緊鄰的 `https://` 或 `http://` 當字串起點；起點前 4 位元組當小端長度 L，若「網址前綴長度 < L ≤ 256 且不超出資料」就取 `data[起點:起點+L]`，否則用退回規則；token 是主機後的第一段路徑。f-token 樣式是 `^f\d{8}_[A-Za-z0-9_-]{8,40}$`，不符合就當沒有。`Verify`：5xx 與連線錯誤照原樣回傳（不是 `ErrNotOnCDN`），其餘非 200/206 回 `ErrNotOnCDN`（訊息帶狀態碼）
- [ ] **Step 4:** `go test ./internal/token/` → PASS
- [ ] **Step 5:** Commit `feat: 專案骨架與 token 的擷取、驗證`

### Task 2: `internal/apkpure`

**Files:**
- Create: `internal/apkpure/apkpure.go`、`internal/apkpure/apkpure_test.go`

**Interfaces:**
- Produces:
  ```go
  package apkpure
  var ErrNoVersions = errors.New("no version in the APKPure response")
  type Version struct {
      Name string    // "1.120.0"
      Code int       // 501
      Size int64     // bytes of the XAPK
      URL  string    // download URL
      Date time.Time // UTC
  }
  func Parse(body []byte, now time.Time) ([]Version, error) // ErrNoVersions when none
  func Latest(vs []Version) Version                         // vs is not empty
  type Client struct {
      HTTP *http.Client
      URL  string // ends with "package_name="
  }
  func (c Client) Versions(ctx context.Context, pkg string, now time.Time) ([]Version, error)
  ```

回應的形狀（實測，設計第 3 節第 4 點）：每個版本一段，以位元組 `version_list` 開頭。段內的下載網址前面是 `XAPK` `J` 再加 protobuf 的 varint 長度（實測 `J\xa2\x03` = 418），網址路徑含 `/b/XAPK/`；每個日期前面是長度位元組 `\x19`，格式 `2026-11-26T03:06:58+00:00`，一段有三個：有效期限（查詢時間加兩天）、版本日期、app 建立日期。網址的 `c` 參數以 `|` 分段（URL 編碼成 `%7C`），最後一段是不補 `=` 的 base64url，解開是 `dev=Project Moon&t=xapk&s=1479063764&vn=1.120.0&vc=501`。

- [ ] **Step 1: 寫失敗的測試。** 輔助函式 `block(url string, dates ...string) []byte` 照上面的形狀組一段（網址用 varint 長度、日期用 `\x19`，前後塞幾個非文字位元組），`dlURL(host, id, name string, code int, size int64) string` 組下載網址。
  - `TestParse`：兩段（1.120.0/501/1479063764/`2026-11-26T03:06:58+00:00`、1.119.1/494/1468497151/`2026-11-19T03:03:35+00:00`），`now` = 2026-12-01T11:21:30Z，每段的日期順序是「now+2 天、版本日期、`2023-02-04T10:44:36+00:00`」→ 兩個 `Version`，欄位全對，`Date` 是版本日期且為 UTC
  - `TestParseURLExact`：網址後面緊接可列印位元組（例如 `"Zabc"`）→ `URL` 不含它們（照 varint 長度取）
  - `TestParseSkipsBroken`（Review Focus 5）：三段裡一段沒有網址、一段的 base64 解不開、一段正常 → 只回正常那一段；一段沒有任何「不晚於 now」的日期 → 略過
  - `TestParseNone`：空的回應、只有壞段的回應 → `errors.Is(err, ErrNoVersions)`
  - `TestLatest`：代碼 501 勝過 494；同是 494 時日期新的勝；代碼與日期都相同時取排在前面的
  - `TestVersions`：`httptest` 伺服器檢查查詢字串裡的 `package_name=com.ProjectMoon.LimbusCompany` 與四個標頭的值，回兩段 → 兩個 `Version`；回 500 → 錯誤，且不是 `ErrNoVersions`
- [ ] **Step 2:** `go test ./internal/apkpure/` → 編譯失敗
- [ ] **Step 3: 實作。** 版本日期 = 段內「不晚於 `now`」的日期裡最新的。網址：找 `/b/XAPK/` 所在的 `https?://` 起點，起點前的 varint（1 或 2 位元組）當長度，取出後必須全是可列印 ASCII 且含 `/b/XAPK/`；varint 不合理時退回「取到第一個不是可列印 ASCII 的位元組」。`s`、`vn`、`vc` 缺一就略過那一段。`Versions` 讀回應最多 8 MiB
- [ ] **Step 4:** `go test ./internal/apkpure/` → PASS
- [ ] **Step 5:** Commit `feat: 讀 APKPure 的版本 API`

### Task 3: `internal/rangefile`

**Files:**
- Create: `internal/rangefile/rangefile.go`、`internal/rangefile/rangefile_test.go`

**Interfaces:**
- Produces:
  ```go
  package rangefile
  var ErrNoRange = errors.New("the server does not serve byte ranges")
  var ErrTooMuch = errors.New("more bytes requested than the limit allows")
  type Options struct {
      BlockSize int64 // default 256 KiB
      MaxBytes  int64 // most bytes fetched over the life of the File; default 32 MiB
  }
  type File struct{ /* unexported */ }
  func Open(ctx context.Context, client *http.Client, url string, opt Options) (*File, error)
  func (f *File) Size() int64
  func (f *File) ModTime() time.Time // zero without Last-Modified
  func (f *File) ReadAt(p []byte, off int64) (int, error) // io.ReaderAt
  func (f *File) Requests() int
  func (f *File) Fetched() int64
  ```

- [ ] **Step 1: 寫失敗的測試。** 測試用伺服器 `serve(content []byte)`：`/file` 用 `http.ServeContent`（支援 Range，帶固定的 `Last-Modified`）；`/redir` 302 到 `/file?sig=N`；計數每個路徑的請求數與送出的位元組數。
  - `TestOpen`：`Size()` 等於內容長度，`ModTime()` 等於伺服器的時間；`Open` 只送出 1 個位元組的內容
  - `TestReadAt`：內容 1 MiB 的亂數，`BlockSize` 4096；讀數個位移與長度（跨區塊、檔尾、長度 0）都與原內容相同；讀超過檔尾回 `io.EOF` 與已讀到的位元組數；`ReadAt` 滿足 `io.ReaderAt`（用 `io.NewSectionReader` 讀一段比對）
  - `TestCache`：同一個區塊讀兩次只發一個請求；相鄰的多個缺的區塊合成一個請求
  - `TestRedirect`：從 `/redir` 開；第一次之後的讀取直接打轉址後的網址（`/redir` 的請求數是 1）
  - `TestExpiredRedirect`（Review Focus 2）：伺服器在第 N 個 `/file?sig=` 請求後對舊的 `sig` 回 403、`/redir` 發新的 `sig` → 讀取仍成功，`/redir` 的請求數是 2
  - `TestNoRange`（Review Focus 1）：伺服器不理會 Range、回 200 與整個檔（內容 8 MiB）→ `Open` 回 `errors.Is(err, ErrNoRange)`，而且用戶端讀進來的位元組遠小於整個檔（斷言伺服器送出的位元組 < 1 MiB，或用自訂的 `RoundTripper` 數讀取量）
  - `TestMaxBytes`：`MaxBytes` 8192，讀超過後回 `errors.Is(err, ErrTooMuch)`
  - `TestNotFound`：404 → 錯誤訊息含狀態碼，不是 `ErrNoRange`
- [ ] **Step 2:** `go test ./internal/rangefile/` → 編譯失敗
- [ ] **Step 3: 實作。** `Open` 發 `Range: bytes=0-0`，從 `Content-Range` 的總長度得到 `Size`，記下 `resp.Request.URL`（轉址後）供之後使用；之後的請求若不是 206，就用原網址重做一次（只重做一次）。回 200 時不讀內容，直接關掉連線。每個請求用 `ctx`。不需要可同時呼叫（單一 goroutine 使用），但要寫在型別的註解裡
- [ ] **Step 4:** `go test ./internal/rangefile/` → PASS
- [ ] **Step 5:** Commit `feat: 以 HTTP Range 隨機讀取遠端檔案`

### Task 4: `internal/xapk`

**Files:**
- Create: `internal/xapk/xapk.go`、`internal/xapk/xapk_test.go`

**Interfaces:**
- Produces:
  ```go
  package xapk
  var ErrNoPack = errors.New("the package has no such inner archive")
  var ErrNoEntry = errors.New("the inner archive has no such file")
  var ErrCompressed = errors.New("the inner archive is compressed and cannot be read in place")
  const MaxEntry = 1 << 20
  // ReadInner reads the file named entry from the zip named pack inside the zip r.
  func ReadInner(r io.ReaderAt, size int64, pack, entry string) ([]byte, error)
  ```

- [ ] **Step 1: 寫失敗的測試。** 輔助函式 `makeZip(method uint16, files map[string][]byte) []byte`（`zip.Writer` 的 `CreateHeader`）。
  - `TestReadInner`：外層（stored）含 `icon.png` 與 `UnityDataAssetPack.apk`；內層（stored）含數個檔與目標檔 → 回目標檔內容
  - `TestInnerEntryDeflated`：內層的目標檔是 deflate → 仍讀得出來
  - `TestOuterCompressed`：外層把 `UnityDataAssetPack.apk` 用 deflate 存 → `ErrCompressed`
  - `TestNoPack`、`TestNoEntry`：對應的錯誤
  - `TestEntryTooLarge`：目標檔 2 MiB → 錯誤（訊息含大小），不回內容
  - `TestNotAZip`：亂數位元組 → 錯誤
  - `TestReadsLittle`：外層放一個 4 MiB 的填充檔與內層 zip（內層再放 4 MiB 的填充檔），用會計數的 `io.ReaderAt` 包起來 → 讀到的位元組數 < 300 KiB（確認沒有讀檔案內容，只讀目錄與目標檔）
- [ ] **Step 2:** `go test ./internal/xapk/` → 編譯失敗
- [ ] **Step 3: 實作。** 外層 `zip.NewReader(r, size)`；`pack` 的 `Method` 必須是 `zip.Store`，用 `DataOffset()` 與 `UncompressedSize64` 做 `io.NewSectionReader` 再開一次。`zip.ErrInsecurePath` 不算錯誤（Android 的包不會被解到磁碟）
- [ ] **Step 4:** `go test ./internal/xapk/` → PASS
- [ ] **Step 5:** Commit `feat: 讀出 XAPK 內層 zip 的單一檔案`

### Task 5: `internal/status` 與 `internal/update`

**Files:**
- Create: `internal/status/status.go`、`internal/status/status_test.go`
- Create: `internal/update/update.go`、`internal/update/update_test.go`、`internal/update/fake_test.go`

**Interfaces:**
- Consumes: Task 1–4 的全部 Produces
- Produces:
  ```go
  package status
  type Latest struct {
      Token     string `json:"token"`
      FToken    string `json:"f_token,omitempty"`
      CreatedAt string `json:"created_at"` // "2006-01-02 15:04:05", UTC
  }
  type Source struct {
      Name         string `json:"name"` // "apkpure"
      Package      string `json:"package"`
      Version      string `json:"version"`
      VersionCode  int    `json:"version_code"`
      FileSize     int64  `json:"file_size"`
      FileModified string `json:"file_modified,omitempty"` // RFC 3339, UTC
  }
  type File struct {
      LatestToken Latest `json:"latest_token"`
      Source      Source `json:"source"`
  }
  func Load(path string) (f File, ok bool, err error) // ok false: no such file
  func Save(path string, f File) error                // two-space indent, final newline, written via a temp file and rename

  package update
  var ErrFinding = errors.New("finding") // wraps what exits with 1
  type Config struct {
      HTTP           *http.Client
      APIURL         string
      Package        string
      Pack           string
      Entry          string
      VerifyTemplate string
      Now            func() time.Time
      PendingWindow  time.Duration
  }
  func Defaults() Config // the values of Global Constraints; HTTP with a 60 s timeout; Now = time.Now
  type Found struct {
      Tokens       token.Tokens
      Version      apkpure.Version
      FileModified time.Time
  }
  func Latest(ctx context.Context, cfg Config) (Found, error)
  type Result struct {
      Changed     bool   `json:"changed"`
      Written     bool   `json:"written"`
      Pending     string `json:"pending,omitempty"`
      Token       string `json:"token,omitempty"`
      FToken      string `json:"f_token,omitempty"`
      CreatedAt   string `json:"created_at,omitempty"`
      Version     string `json:"version,omitempty"`
      VersionCode int    `json:"version_code,omitempty"`
  }
  func Update(ctx context.Context, cfg Config, statusPath string) (Result, error)
  ```
  錯誤的分類：查不到與驗證不過（`apkpure.ErrNoVersions`、`xapk.ErrNoPack`／`ErrNoEntry`／`ErrCompressed`、`token.ErrNotFound`／`ErrNotOnCDN`、`rangefile.ErrNoRange`、舊 token 蓋新 token）都要讓 `errors.Is(err, update.ErrFinding)` 為真；其餘（網路、檔案）不是。

- [ ] **Step 1: 寫 `status` 的失敗測試。**
  - `TestSaveLoad`：存再讀，內容相同；檔案內容逐字等於設計 5.4 的範例（兩格縮排、結尾換行）
  - `TestOmitFToken`：`FToken` 空 → JSON 沒有 `f_token`
  - `TestLoadMissing`：不存在 → `ok == false`、`err == nil`
  - `TestLoadBroken`（Review Focus 3）：空檔、`{`、`{"latest_token":{}}`（沒有 token）→ `err != nil`
  - `TestDownstreamShape`：存出來的檔用 `struct{ LatestToken *struct{ Token, CreatedAt string } }`（JSON 名稱 `latest_token`、`token`、`created_at`）解得出 token 與 `created_at`，且 `created_at` 符合 `^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$`
- [ ] **Step 2: 實作 `status`**，`go test ./internal/status/` → PASS
- [ ] **Step 3: 寫 `update` 的失敗測試。** `fake_test.go` 提供一個 `httptest` 假世界 `world`：`/api?…package_name=` 回 Task 2 形狀的版本列表（網址指向本機的 `/dl/<id>`）、`/dl/<id>` 以 `http.ServeContent` 送兩層 zip（內層目標檔由 Task 1 的 Unity 字串形狀組成）、`/cdn/{token}/…` 對登記過的 token 回 206 其餘 404；可設定每個版本的 token、日期、檔案是否存在，並計數各路徑的請求。`cfg` 指向它，`Now` 固定。
  - `TestLatest`：回 `Found`，token、f-token、版本、`FileModified` 都對
  - `TestUpdateFirst`：沒有狀態檔 → `Changed`、`Written` 為真；檔案內容符合 5.4 的形狀，`created_at` 是版本日期的 `2006-01-02 15:04:05`（UTC），`file_modified` 是 RFC 3339
  - `TestUpdateSameSource`：再跑一次 → `Changed`、`Written` 為假；`/dl/` 與 `/cdn/` 的請求數沒有增加
  - `TestUpdateSameTokenNewSource`：最新版換成另一個代碼／大小但 token 相同 → `Changed` 假、`Written` 真；檔裡的來源更新、`latest_token` 不變；再跑一次不發 `/dl/` 請求
  - `TestUpdateNewToken`：新版有新 token → `Changed` 真，檔案換成新的
  - `TestUpdateOlderToken`：狀態檔是 `l20261126_…`，最新版讀出 `l20261119_…` → `errors.Is(err, ErrFinding)`，檔案內容不變
  - `TestUpdateSameDayToken`：日期相同、token 不同 → 接受（`Changed` 真）
  - `TestPending`：最新版日期是 `Now` 前 1 小時，而 (a) `/dl/` 回 404、(b) 內層沒有目標檔、(c) CDN 回 404 → 各自 `err == nil`、`Pending != ""`、`Written` 假、檔案不變
  - `TestNotPendingAfterWindow`：同樣三種情況但版本日期是 7 小時前 → (b)(c) `errors.Is(err, ErrFinding)`；(a) 有錯誤且不是 `ErrFinding`
  - `TestAPIFails`：API 回 500 → 錯誤且不是 `ErrFinding`，即使沒有狀態檔也不是 pending；API 回空內容 → `ErrFinding`
  - `TestBrokenStatus`：狀態檔壞掉 → 錯誤、不是 `ErrFinding`、檔案沒被改寫、沒有發任何請求
  - `TestNoFToken`：目標檔沒有 fmod 網址 → 成功，檔裡沒有 `f_token`
- [ ] **Step 4:** `go test ./internal/update/` → 編譯失敗
- [ ] **Step 5: 實作 `update`**，照設計 5.3 的七個步驟。`Update` 先讀狀態檔再發請求。pending 的判斷：`cfg.Now().Sub(version.Date) < cfg.PendingWindow`，只套用在第 4–6 步的錯誤
- [ ] **Step 6:** `go test ./internal/...` → PASS
- [ ] **Step 7:** Commit `feat: 狀態檔與更新流程`

### Task 6: CLI `cmd/limbus-token`

**Files:**
- Create: `cmd/limbus-token/main.go`、`cmd/limbus-token/main_test.go`

**Interfaces:**
- Consumes: `update.Defaults`、`update.Latest`、`update.Update`、`update.ErrFinding`
- Produces: `func run(ctx context.Context, args []string, stdout, stderr io.Writer, cfg update.Config) int`；`main` 以 `update.Defaults()` 與 `os.Args[1:]` 呼叫它

指令與旗標：

- `limbus-token latest [--json]`
- `limbus-token update --status FILE [--json]`
- 兩者共用（預設值見 Global Constraints，旗標在子指令名稱之後）：`--package`、`--api-url`、`--pack`、`--entry`、`--verify-url`、`--timeout`（整個指令的期限，預設 `5m`）

輸出：

- `latest`：文字是一行 `<token> (<created_at>) from APKPure <version> (<version_code>)`；`--json` 是 `{"token","f_token","created_at","version","version_code","file_modified"}`
- `update`：`--json` 是 `update.Result`；文字是 `changed: …`、`unchanged: …`、`source updated: …`、`pending: <原因>` 其中一行
- 錯誤一律寫到 stderr，一行，以 `limbus-token: ` 開頭；`--json` 時 stdout 不印任何東西

- [ ] **Step 1: 寫失敗的測試**（直接呼叫 `run`，`cfg` 指向與 Task 5 同形狀的假伺服器；把 Task 5 的 `world` 搬到 `internal/updatetest` 供兩邊使用）。
  - `TestLatestText`、`TestLatestJSON`：exit 0，輸出如上
  - `TestUpdateJSON`：第一次 `{"changed":true,"written":true,…}`，第二次 `{"changed":false,"written":false,…}`，exit 都是 0
  - `TestUpdatePending`：exit 0，JSON 有 `pending`
  - `TestExitCodes`：沒有子指令、未知子指令、未知旗標、`update` 沒有 `--status`、多餘的參數 → 1；驗證 404（版本已過期限）→ 1；API 回 500 → 2；狀態檔壞掉 → 2
  - `TestFlagsOverride`：用 `--api-url`、`--verify-url`、`--entry` 覆寫 `cfg` 的值後行為跟著變（例如 `--entry` 指到不存在的檔 → 1）
  - `TestTimeout`：`--timeout 50ms` 而伺服器延遲 → 2
- [ ] **Step 2:** `go test ./cmd/...` → 編譯失敗
- [ ] **Step 3: 實作**（`flag.NewFlagSet`，`ContinueOnError`，輸出導到 `io.Discard`）
- [ ] **Step 4:** `go test ./...` → PASS
- [ ] **Step 5: 實際連線確認。** `go build -o bin/limbus-token ./cmd/limbus-token && bin/limbus-token latest --json`，預期 `token` 是 `l20261126_CyAvkL3PNEtM8xcoews6`、`f_token` 是 `f20261126_L5cWdTOpjwgakDkvp30w`、`created_at` 是 `2026-11-26 03:06:58`（若 12-03 的版本已上架則是新的 token；以 `raw` 分支或官方 CDN 對照）。再跑兩次 `bin/limbus-token update --status /tmp/…/status.json --json`：第一次 `changed: true`，第二次兩個都是 false
- [ ] **Step 6:** Commit `feat: limbus-token 指令`

### Task 7: workflow、README、移除試驗

**Files:**
- Create: `.github/workflows/token.yml`、`.github/workflows/ci.yml`、`README.md`
- Move: `spike/results/google-play.md` → `docs/research/2026-12-01-google-play.md`；`spike/results/apk-mirror.md` → `docs/research/2026-12-01-apk-mirror.md`
- Delete: `spike/`、`.github/workflows/spike-google-play.yml`、`.github/workflows/spike-apk-mirror.yml`

- [ ] **Step 1: `ci.yml`。** `on: [push, pull_request]`；`actions/checkout@v5`、`actions/setup-go@v6`（`go-version-file: go.mod`）；`test -z "$(gofmt -l .)"`、`go vet ./...`、`go test ./...`。`permissions: contents: read`
- [ ] **Step 2: `token.yml`**，照設計 5.6：
  - `on.schedule`：`50 2 * * 4`、`0,10,20 3 * * 4`；`on.workflow_dispatch`
  - `permissions: { contents: write, issues: write }`；`concurrency: { group: token, cancel-in-progress: false }`；`timeout-minutes: 20`
  - 步驟：checkout → setup-go → `go build -o bin/limbus-token ./cmd/limbus-token` → 取出 `status` 分支到 `.work/status`（遠端沒有就 `git worktree add --orphan -b status .work/status`）→ `bin/limbus-token update --status .work/status/status.json --json`（把 `changed`、`written`、`pending`、`token`、`created_at`、`version`、`version_code` 寫進步驟的 output；輸出值先檢查只含 `[A-Za-z0-9_:. -]` 再寫，`pending` 用 `::warning::` 印出、不寫進 output）→ `written` 為 true 時以 `github-actions[bot]` 的身分提交並 `git push origin status`（訊息見設計 5.6）→ `changed` 為 true 且有 `TRANSLATE_DISPATCH_TOKEN` 時 `sleep 360` 後對 `repos/tool-jx3/limbus-translate/dispatches` 發 `{"event_type":"limbus_update"}`
  - 失敗（`if: failure()`）：沒有開著的、標題是「token 檢查失敗」的 issue 就開一個，內文是這次執行的網址；成功（`if: success()`，且不是 pending）：把開著的同標題 issue 關掉並留言這次執行的網址
  - secret 不能直接用在 `if`：用 job 層級的 `env: HAS_DISPATCH_TOKEN: ${{ secrets.TRANSLATE_DISPATCH_TOKEN != '' }}`
- [ ] **Step 3: `README.md`**（臺灣繁體中文），照設計 5.9：用途；`status.json` 的網址與格式；怎麼接到 `limbus-translate`（`LIMBUS_STATUS_URL`、`TRANSLATE_DISPATCH_TOKEN`）；指令與 exit code；排程時間與「超過 03:20 UTC 才上架的那一週要手動觸發」；來源是第三方鏡像站與驗證方式；內層檔名變了怎麼找（下載整包後搜尋 `limbuscompanycdn.org`）；授權
- [ ] **Step 4:** 搬報告、刪 `spike/` 與兩個試驗 workflow；設計文件裡指向 `spike/results/` 的地方改成 `docs/research/`
- [ ] **Step 5:** 用 `python3 -c 'import yaml,sys;[yaml.safe_load(open(f)) for f in sys.argv[1:]]' .github/workflows/*.yml` 確認 YAML 可解析；把 `token.yml` 裡取出 `status` 分支與提交的 shell 片段在一個暫存的 git repo 裡各跑一次（分支不存在、分支已存在兩種情況）
- [ ] **Step 6:** `gofmt -l . && go vet ./... && go test ./...` 乾淨後 Commit `feat: 排程 workflow、README；移除試驗`，推送
- [ ] **Step 7: 推送後確認。** `ci.yml` 的執行要成功；手動觸發一次 `token.yml`（`gh api -X POST repos/tool-jx3/limbus-token/actions/workflows/token.yml/dispatches -f ref=claude/vigilant-babbage-d1c40q`），執行成功後 `status` 分支的 `status.json` 要與本機 `limbus-token latest --json` 的結果一致；再觸發一次，不應產生新的提交
