# limbus-token 設計：從 APKPure 的 Android 安裝檔取得官方 CDN token

2026-12-01

## 1. 目的

《Limbus Company》官方語言包的網址是
`https://downloadcommon.limbuscompanycdn.org/{token}/Assets/Resources_moved/Localize/localize_{lang}.zip`。
`{token}`（例如 `l20261126_CyAvkL3PNEtM8xcoews6`）每次遊戲更新都換，而且寫在遊戲本體裡，沒有公開的查詢介面。

`limbus-translate` 目前靠第三方的「狀態 API」拿 token（secret `LIMBUS_STATUS_URL`）。這個專案要讓我們自己用 GitHub Actions 拿到 token，不依賴別人的服務，也不需要任何帳號。

## 2. 目標、非目標、不能發生的事

目標：

- GitHub Actions 定期檢查，遊戲更新後自動取得新的 token，公布成一個固定網址的 JSON
- JSON 與現在的狀態 API 同格式，`limbus-translate` 只要把 `LIMBUS_STATUS_URL` 指過來，不改程式
- 不需要帳號或 secret 就能運作
- 也能在本機用一個指令查目前的 token

非目標：

- 下載或解開語言包（`limbus-translate` 的 `lct fetch` 負責）
- Steam、Google Play 這兩個來源（見第 4 節）
- 架設常駐的 API 服務

不能發生的事：

- 公布一個沒有在官方 CDN 驗證過的 token
- 用比較舊的 token 蓋掉比較新的
- 安裝或執行從鏡像站下載的任何東西（只讀位元組找字串）
- 查不到時安靜地什麼都不做（要讓 workflow 失敗，GitHub 才會通知）
- 對 APKPure 或官方 CDN 發出不必要的大量請求

## 3. 已實測的事實

2026-12-01 以一次性的試驗（在 GitHub runner 上）與本機實測，報告在 `docs/research/2026-12-01-google-play.md` 與 `docs/research/2026-12-01-apk-mirror.md`：

1. **Android 版的 token 和 Steam 版相同。** APKPure 的 1.120.0 裡是 `l20261126_CyAvkL3PNEtM8xcoews6`，1.119.1 裡是 `l20261119_4Eq_wJ8_ZGT2-Y1MVwFc`，1.119.0 裡是 `l20261112_5pAcdxbyP1RC08yIrdPw`，都與 `limbus-translate` 的 `raw` 分支同一週的 token 相同。
2. **token 的位置。** XAPK 是一個 zip，裡面的 `UnityDataAssetPack.apk` 也是 zip；token 在它的 `assets/bin/Data/b7795fcd99db8fe4c8b47c611c67639a`（860 位元組的 Unity 序列化檔）。同一個檔還有 fmod 的 token（`downloadfmod.limbuscompanycdn.org/f20261126_…`）。看過的三個版本檔名都相同。
3. **兩層 zip 都沒有壓縮（stored）。** 所以可以用 HTTP Range 只抓需要的部分：外層目錄、內層目錄、那一個檔。試驗用的腳本實測 7 個請求、約 45 萬位元組；完成後的指令以 256 KiB 為單位讀取，實測 6 個請求、約 110 萬位元組。都不必下載整包（1.48 GB）。
4. **APKPure 的版本 API。** `GET https://api.pureapk.com/m/v3/cms/app_version?hl=en-US&package_name=com.ProjectMoon.LimbusCompany`，標頭 `x-cv: 3172501`、`x-sv: 29`、`x-abis: arm64-v8a`、`x-gp: 1`（與 EFForg/apkeep 相同）。回應是二進位（protobuf），每個版本一段，以 `version_list` 開頭，裡面有下載網址與日期。
   - 下載網址：`https://download.pureapk.com/b/XAPK/<id>?…&c=2|GAME_STRATEGY|<base64>`；最後那段 base64 解開是 `dev=Project Moon&t=xapk&s=<檔案大小>&vn=<版本名稱>&vc=<版本代碼>`
   - 每段有三個日期：網址的有效期限（查詢時間加兩天）、這個版本的日期、app 建立日期
   - 同一個版本代碼可能有兩段（檔案大小不同）。看過的一組（版本代碼 494）是不同 CPU 架構的包（一個帶 `config.arm64_v8a.apk`，一個帶 `config.armeabi_v7a.apk`），兩個都有 `UnityDataAssetPack.apk`，裡面的 token 相同
   - 列出的每一段都是 `/b/XAPK/`、`t=xapk`
5. **下載。** `download.pureapk.com` 回 302 到 `data.winudf.com`（tencent-cos）。不接受 HEAD（405）；GET 加 Range 回 206，有 `Content-Range` 與 `Last-Modified`。
6. **延遲。** 1.120.0：token 建立 02:52 UTC，API 記的日期 03:06:58，檔案 `Last-Modified` 03:51:23（約晚一小時）。1.119.1：`Last-Modified` 03:06:15（約晚 18 分鐘）。只有兩週的資料。
7. **官方 CDN 可以驗證 token。** 存在的 token 回 200，亂寫的回 404。
8. **GitHub runner 連得到 APKPure**（apkeep 在 runner 上 40 秒下載完整包）。
9. **`tool-jx3/limbus-token` 是公開的 repo**，所以 raw.githubusercontent.com 的網址不需要認證，排程也不計 Actions 的分鐘數。

沒有看到的：新版本剛出現在 API、檔案還沒放好的那段時間，下載會回什麼。

## 4. 考慮過的做法

| 做法 | 結果 |
|---|---|
| Steam：登入後只下載 `resources.assets`（LCTA 的自架服務這樣做） | 匿名下載被拒（實測「not available from this account」）；需要專用 Steam 帳號。決定不準備帳號 |
| Google Play 匿名（goopdl、gplay-cli 用 Aurora 的發放站） | 發放站對 GitHub runner 與本機都回 403，而且營運者表明只給 Aurora Store 的使用者 |
| Google Play 用自己的 Google 帳號（apkeep、goopdl、gplaydl） | 需要拋棄式帳號與 secret，未實測。保留為日後的備案 |
| APKPure，整包下載 | 可行，但每次 1.5 GB |
| **APKPure，用 Range 只抓需要的部分** | **採用。** 不用帳號，每次約 1 MB |

採用最後一個的理由：唯一不需要帳號又實測可行的來源；鏡像站是第三方，但 token 會對官方 CDN 驗證，拿到被改過的檔案最多是「查不到」，不會讓下游下載到假的語言包。

## 5. 設計

### 5.1 組成

Go 寫的單一指令 `limbus-token`（module `github.com/tool-jx3/limbus-token`，只用標準函式庫），加上兩個 workflow。以下標「我的決定」的是我替你做的選擇，其餘是你說過的或實測的結果。

- 語言用 Go、只用標準函式庫：與 `limbus-translate` 一致；`archive/zip` 可以直接讀「支援隨機讀取的來源」，套上 HTTP Range 就能讀遠端 zip（我的決定）
- 不使用 apkeep：它只能整包下載（我的決定）

套件：

| 套件 | 做什麼 |
|---|---|
| `internal/apkpure` | 問版本 API，從二進位回應取出每個版本的下載網址、版本名稱、版本代碼、檔案大小、日期；挑出最新的 |
| `internal/rangefile` | 把一個網址變成 `io.ReaderAt`：跟隨轉址、用 Range 讀、以固定大小的區塊快取，減少請求數 |
| `internal/xapk` | 用 `archive/zip` 開外層 → 找到 `UnityDataAssetPack.apk` → 以它的資料位移開內層 → 讀出指定的檔 |
| `internal/token` | 從位元組裡找 `downloadcommon…/l…` 與 `downloadfmod…/f…`；對官方 CDN 驗證 |
| `internal/status` | 讀寫 `status.json`；判斷要不要更新 |
| `cmd/limbus-token` | CLI |

### 5.2 指令

- `limbus-token latest [--json]`：查 APKPure 最新版的 token，驗證後印出。不寫任何檔
- `limbus-token update --status FILE [--json]`：讀 `FILE`（可以不存在），必要時查 token，有新的就改寫 `FILE`；輸出裡有 `changed`

exit code 與 `lct` 一致：0 成功（`update` 沒有變化、或新版本還沒準備好，也是 0）、1 使用者錯誤或查不到／驗證不過、2 系統錯誤（網路、檔案）。

各個網址（版本 API、套件名稱、內層檔名、驗證用的路徑）有預設值，可以用旗標覆寫，測試用這些旗標指到假的伺服器。

### 5.3 `update` 的流程

1. 問 APKPure 的版本 API，取出所有版本
2. 挑最新的：版本代碼最大的；同代碼有多段時取日期最新的；日期也相同就取回應裡排在前面的（哪一段都可以，見第 3 節第 4 點）
3. 與 `FILE` 裡記的來源比較：版本代碼、檔案大小都相同就結束（`changed: false`、`written: false`），不再發請求
4. 用 Range 讀出 `UnityDataAssetPack.apk` 裡的 `assets/bin/Data/b7795fcd99db8fe4c8b47c611c67639a`，同時記下檔案的 `Last-Modified`
5. 找出 token（必須有）與 fmod 的 token（有就記，沒有就不寫 `f_token`，不算失敗）。找不到檔或找不到 token 算失敗，訊息說明是哪一步
6. 驗證：對 `https://downloadcommon.limbuscompanycdn.org/{token}/Assets/Resources_moved/Localize/localize_kr.zip` 發 GET 加 `Range: bytes=0-0`，要回 200 或 206，否則算失敗。fmod 的 token 不驗證（沒有已知可驗證的網址，下游也不使用），照檔案裡的樣子記下
7. 與 `FILE` 裡的 token 比較：
   - 相同：改寫 `FILE` 的來源資訊（版本、代碼、大小、`file_modified`），`changed: false`、`written: true`。這樣下一次會在第 3 步結束
   - 新 token 的日期（`l` 後面的八位數）比現有的舊：exit 1，不改檔
   - 其他：改寫 `FILE`，`changed: true`、`written: true`

第 4 步多一個檢查（最終審查後加的）：實際讀到的檔案大小必須等於 API 對這個版本列的大小。APKPure 若在新檔放好之前先列出新版本、網址卻還送出前一版的檔，讀到的會是前一版的 token，而那個 token 驗證得過；不檢查就會把舊 token 記成新版本的。

第 4 到 6 步失敗時分兩種（我的決定；範圍在最終審查後縮小）：

- **新版本還沒準備好**：只限三種情況，而且這個版本在 API 上的日期距離現在不到 6 小時：下載端回 4xx（檔案還沒放上去）、讀到的檔案大小與列出的不同（還是前一版的檔）、官方 CDN 還沒有這個 token。exit 0，不改檔，輸出 `changed: false`、`written: false`、`pending: "<原因>"`，並在 Actions 記一個警告。下一次執行會再試
- **其他一律是失敗**，不管版本多新：包裡沒有那個內層檔、檔裡沒有 token、內層 zip 被壓縮（exit 1）；網路錯誤、5xx（exit 2）。這些等也不會好，而排程的四次執行都落在 6 小時內，若也算「還沒準備好」就永遠不會報出來
- 超過 6 小時後，上面三種「還沒準備好」的情況也是失敗：大小不同、CDN 沒有是 exit 1，下載端 4xx 是 exit 2

第 1 步失敗（API 連不上或回應解析不出任何版本）一律是錯誤：連不上 exit 2，解析不出 exit 1。

查不到時原本不自動掃描其他檔（我的決定），2026-12-02 改成有備援，見 5.10。

### 5.4 `status.json`

```json
{
  "latest_token": {
    "token": "l20261126_CyAvkL3PNEtM8xcoews6",
    "f_token": "f20261126_L5cWdTOpjwgakDkvp30w",
    "created_at": "2026-11-26 03:06:58"
  },
  "source": {
    "name": "apkpure",
    "package": "com.ProjectMoon.LimbusCompany",
    "version": "1.120.0",
    "version_code": 501,
    "file_size": 1479063764,
    "file_modified": "2026-11-26T03:51:23Z"
  }
}
```

- `latest_token` 與現在的狀態 API 同格式；`limbus-translate` 的 `ParseStatus` 只讀 `token` 與 `created_at`，多的欄位不影響
- `created_at` 用 APKPure API 對這個版本記的日期，UTC，格式 `YYYY-MM-DD HH:MM:SS`（我的決定：同一個 token 每次算出來都一樣，而且與原本狀態 API 的時間只差幾分鐘）
- `f_token` 是檔案裡看到的值，沒有驗證過；找不到就沒有這個欄位
- 檔案裡不放「檢查時間」這種每次都變的欄位：token 與來源都沒變就不會有新的提交

### 5.5 公布的位置

`status.json` 放在這個 repo 的 `status` 分支（只有這一個檔，只由 CI 寫入，與 `limbus-translate` 的 `raw`、`tw` 分支同樣的規矩）。網址：

`https://raw.githubusercontent.com/tool-jx3/limbus-token/status/status.json`

（我的決定：不必開 GitHub Pages，分支的歷史就是 token 的歷史。raw.githubusercontent.com 有大約五分鐘的快取。）

### 5.6 workflow

`token.yml`：

- 觸發：週四 02:50–04:10 UTC 每 10 分鐘一次，共九次（`50 2 * * 4`、`*/10 3 * * 4`、`0,10 4 * * 4`）；手動（`workflow_dispatch`）。排程時間是你指定的（2026-12-01）
  - 原本指定到 03:20，同一天改成到 04:10：11-26 的檔案 03:51 才放上 APKPure，到 03:20 會全部撲空
  - 這九次都還查不到新版本時，當週要手動觸發一次；臨時修正的版本也是手動觸發
- 步驟：checkout、建置、把 `status` 分支取出到 `.work/status`（不存在就建立空的 orphan 分支）、跑 `limbus-token update --status .work/status/status.json --json`、`written` 為 true 就提交並推送
  - token 變了：訊息 `status: <token> (<created_at>)`
  - 只有來源變了：訊息 `status: source <version> (<version_code>)`
- `concurrency` 設成同一組、不取消進行中的
- `changed` 為 true 且有設定 secret `TRANSLATE_DISPATCH_TOKEN` 時，推送後等 6 分鐘（raw.githubusercontent.com 的快取約五分鐘，太早觸發會讀到舊的），再對 `tool-jx3/limbus-translate` 發 `repository_dispatch`（類型 `limbus_update`，`update.yml` 已經在聽），失敗重試兩次；沒設定或只有來源變了就略過
- 手動執行有一個選項 `notify`：token 沒變也通知一次（不等 6 分鐘）
- 通知失敗開的是另一個 issue「通知 limbus-translate 失敗」，只在通知成功的那次執行關閉：之後的執行查不到新東西、不會再通知，不能把它當成已恢復
- 取出 `status` 分支時，只有 `git ls-remote` 明確回報「沒有這個分支」（exit 2）才建立新的 orphan 分支；其他失敗直接報錯
- `limbus-token` 的輸出含有來自 APKPure 的文字，印到記錄時用 `::stop-commands::` 包起來，不讓任何一行被當成 workflow 指令
- 失敗時的通知（我的決定）：GitHub 的排程失敗信只寄給最後改過排程那一行的帳號，不可靠，所以 workflow 失敗時自己開一個 issue（標題固定，例如「token 檢查失敗」），已經有開著的就不再開、也不留言；之後成功時把它關掉
- 權限：`contents: write`、`issues: write`

`ci.yml`：push 與 PR 時跑 `go vet ./... && go test ./...`。

### 5.7 與 limbus-translate 的銜接（需要你動手或決定）

1. 把 `limbus-translate` 的 secret `LIMBUS_STATUS_URL` 改成第 5.5 節的網址（只有你能改 secret）
2. 時間：`limbus-translate` 的排程是週四 03:35 UTC，APKPure 可能還沒有新版（11-26 是 03:51）。兩個辦法，可以都做：
   - 設定 `TRANSLATE_DISPATCH_TOKEN`（一個能對 `limbus-translate` 發 dispatch 的 fine-grained token），拿到新 token 就立刻觸發
   - 在 `limbus-translate` 的 `update.yml` 多加幾個週四的排程時間（不需要 secret；`lct fetch --check` 沒有新 token 就立刻結束）

   這份設計只做 `limbus-token` 這一邊（含「有 secret 才 dispatch」）。要不要改 `limbus-translate` 的排程，由你決定，另外處理。

### 5.8 測試

- 單元測試不連外：用 `httptest` 起一個支援 Range 與轉址的假伺服器，放測試時現做的兩層 zip；版本 API 的回應用測試時現做的位元組（照第 3 節第 4 點的形狀）
- 涵蓋：挑最新版本、同代碼多段、Range 讀取與區塊快取、zip64、內層檔不存在、沒有 token、驗證 404、舊 token 不蓋新 token、來源沒變就不發請求、exit code
- 實際連線的確認：本機跑一次 `limbus-token latest`，結果要等於 `l20261126_CyAvkL3PNEtM8xcoews6`；推上去後手動跑一次 `token.yml`

### 5.9 其他

- 授權：GPL-3.0，與 `limbus-translate` 的程式碼相同（我的決定）
- `README.md`（臺灣繁體中文）：用途、JSON 格式、網址、指令、workflow、來源與風險、檔名變了怎麼找
- 試驗用的 `spike/` 與兩個 `spike-*.yml` 已移除，兩份報告搬到 `docs/research/`
- 專案與 Release 名稱不使用「Claude Code」「Anthropic」

### 5.10 兩個備援（2026-12-02 加上）

起因：另一個社群專案 `TIMER-err/Limbus-Company-Mobile-Localization` 獨立做出同樣的做法（GitHub Actions 上以 Range 讀 APKPure 的 XAPK），但它不靠版本 API、也不靠固定檔名。這兩處正是原設計只有單一途徑的地方。

- **版本 API 失敗時**（第 1 步的任何錯誤）：改開 `https://d.apkpure.net/b/XAPK/{package}?version=latest`，它轉址到最新的檔。版本名稱與代碼讀外層 zip 的 `manifest.json`（`version_code` 在那裡是字串），套件名稱不符就當成錯誤。版本日期用檔案的 `Last-Modified`，沒有就用當下的時間。這條路無法核對檔案大小（沒有 API 列的大小可以比）。兩條路都失敗時，錯誤的分類照 API 的錯誤（連不上 exit 2、解析不出 exit 1），訊息帶兩邊的原因
- **預設的檔沒有 token 時**（檔不存在，或檔裡沒有 token）：先試 `status.json` 記的 `source.entry`（上一次找到的檔名），再不行就搜尋：列出資源包裡 `assets/bin/Data/` 底下、沒有壓縮、1 到 2,048 位元組的檔，相距 64 KiB 以內的合成一段，每個請求要 20 段（multipart/byteranges，實測 APKPure 的下載端支援），逐一找 token，取日期最新的。實測 892 個檔合成 440 段、約 4.7 MB、約 30 秒
- 找到的檔名不是預設的就記進 `source.entry`；走備援網址就記 `source.via: "latest-url"`
- **備援成功不算失敗，但要讓人知道**：結果多一個 `warning` 欄位說明哪條平常的路失敗了、改走了哪條；workflow 記成警告。不開 issue（token 是好的），但警告會持續到問題修好
- 「還沒準備好」與其他錯誤的分類不變：都找不到 token 仍然是立刻失敗（exit 1）

沒有做的：第一個備援的網址沒有實際連過（開發環境當時連不到 `d.apkpure.net`）；`TIMER-err` 的 README 說 `.com` 的入口對雲端主機可能回驗證頁，所以用 `.net`，這一點沒有驗證。

## 6. 風險

| 風險 | 處理 |
|---|---|
| APKPure 上架比官方晚（目前看到 18 分鐘到一小時） | 排程到 04:10 UTC；更晚才上架的那一週要手動觸發，或之後把排程拉長 |
| APKPure 改 API、擋 runner 或下架這個 app | 版本 API 失敗時有備援網址（5.10）；兩者都失敗才是 workflow 失敗。備案是 Google 帳號那條路 |
| 內層檔名改變 | 自動搜尋小檔並記下新檔名（5.10），同時發出警告；連搜尋都找不到才 exit 1 |
| 兩層 zip 之後改成有壓縮 | 外層壓縮了就無法用 Range 讀內層：exit 1 並說明，屆時改成整包下載 |
| GitHub 對 60 天沒有活動的 repo 停用排程 | 每週有新 token 的提交；長期停更時要手動重新啟用 |
| GitHub 的排程常常晚幾分鐘到幾十分鐘才開始 | 不處理；實際執行時間會比表定的晚 |
| 排程只在預設分支上執行 | repo 目前只有開發分支 `claude/vigilant-babbage-d1c40q`，它就是預設分支，所以 `token.yml` 一推上去排程就會開始跑、開始寫 `status` 分支。之後建立 `main` 並改預設分支要由 repo 的管理者做 |

## 7. 留給實作者決定

- 區塊快取的大小與 HTTP 逾時、重試次數
- 版本 API 回應的解析方式（照 apkeep 用正規表示式，或走 protobuf 的欄位），只要通過第 5.8 節的測試
- CLI 旗標的名稱、`--json` 輸出的欄位名稱（`changed`、`token`、`created_at` 必須有）
- 測試檔的組織方式
