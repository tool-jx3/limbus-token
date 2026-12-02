# limbus-token

取得《Limbus Company》官方 CDN 的 token，公布成一個固定網址的 JSON。

官方語言包的網址是
`https://downloadcommon.limbuscompanycdn.org/{token}/Assets/Resources_moved/Localize/localize_{lang}.zip`，
其中的 `{token}`（例如 `l20261126_CyAvkL3PNEtM8xcoews6`）每次遊戲更新都換，而且只寫在遊戲本體裡。這個專案用 GitHub Actions 把它找出來，不需要任何帳號。

## 公布的內容

`status` 分支的 `status.json`：

<https://raw.githubusercontent.com/tool-jx3/limbus-token/status/status.json>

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

| 欄位 | 意思 |
|---|---|
| `latest_token.token` | 語言包網址裡的 token。寫進檔案前已經對官方 CDN 確認過存在 |
| `latest_token.f_token` | 音效（fmod）那一邊的 token。照遊戲檔案裡的樣子記下，沒有驗證；檔案裡沒有時不會有這個欄位 |
| `latest_token.created_at` | APKPure 對這個版本記的日期，UTC。走備援網址時（見下）沒有這個日期，改用檔案的最後修改時間 |
| `source` | token 是從哪個檔讀出來的：APKPure 上的版本名稱、版本代碼、檔案大小、檔案的最後修改時間（UTC）。走備援時多兩個欄位：`via` 是 `latest-url`（版本 API 失敗，改用備援網址）；`entry` 是實際讀到 token 的檔名（不是預設的那個檔時才有） |

- `status` 分支只有這一個檔，只由 workflow 寫入；它的提交歷史就是 token 的歷史
- raw.githubusercontent.com 有大約五分鐘的快取

## 接到 limbus-translate

`latest_token` 與 [limbus-translate](https://github.com/tool-jx3/limbus-translate) 讀的狀態 API 同格式：

1. 把 limbus-translate 的 secret `LIMBUS_STATUS_URL` 設成上面的網址
2. （選用）在這個 repo 設 secret `TRANSLATE_DISPATCH_TOKEN`：一個能對 `tool-jx3/limbus-translate` 發 `repository_dispatch` 的 token（fine-grained token，該 repo 的 Contents 讀寫權限）。有設定時，拿到新 token 後等 6 分鐘（等快取過期）就觸發 limbus-translate 的 `update.yml`，失敗會重試兩次；沒設定就不觸發，limbus-translate 照自己的排程來讀。手動執行時勾選 `notify`，token 沒變也會再通知一次

## 怎麼找到 token

1. 問 APKPure 的版本 API，挑出 Android 版最新的一個檔（版本代碼最大的）
2. APKPure 的檔是 XAPK，一個 zip；裡面的 `UnityDataAssetPack.apk` 也是 zip，而且兩層都沒有壓縮。所以用 HTTP Range 只讀兩層的目錄與 `assets/bin/Data/b7795fcd99db8fe4c8b47c611c67639a` 這一個檔，總共約 1 MB（6 個請求），不必下載整包（約 1.5 GB）。讀到的檔案大小必須等於 API 列的大小，確保讀的是這個版本的檔
3. 從那個檔裡讀出 `downloadcommon.limbuscompanycdn.org/` 後面的 token
4. 向官方 CDN 要這個 token 底下的 `localize_kr.zip` 的第一個位元組；CDN 有回應才採用

Android 版與 Steam 版的 token 相同（2026-11 的三次更新都對過）。

### 兩個備援

平常的做法有兩個地方依賴 APKPure 與遊戲目前的樣子，各有一個備援。走備援時指令照樣成功，但會說明（文字輸出是標準錯誤的一行 `limbus-token: warning: …`，JSON 是 `warning` 欄位，workflow 會記成警告），因為這表示有東西需要人看一下。

- **版本 API 失敗**（連不上、被拒絕、格式變了）：改用 `https://d.apkpure.net/b/XAPK/com.ProjectMoon.LimbusCompany?version=latest`，這個網址直接通往最新的檔。版本名稱與代碼從包裡的 `manifest.json` 讀；這時沒有 API 的日期，`created_at` 用檔案的最後修改時間，也無法核對檔案大小。`--latest-url ""` 可以關掉這個備援
- **預設的檔裡沒有 token**（遊戲改了檔名）：把資源包裡 `assets/bin/Data/` 底下 2 KB 以內、沒有壓縮的檔全部讀一遍（目前是 892 個），找出放 token 的那個。相鄰的檔合成一段、一個請求要 20 段，實測約 30 秒。找到的檔名記在 `status.json` 的 `source.entry`，下一次直接讀它，不再整個找一遍；警告會一直出現，直到把預設檔名（`internal/update/update.go` 的 `Defaults`）改成新的

第二個備援在 2026-12-02 對實際的安裝檔測過（故意給錯的檔名，找回了正確的檔）。第一個備援只測過「API 失敗後從包裡的 `manifest.json` 讀版本」這一段，`d.apkpure.net` 這個網址本身還沒有實際連過。

**來源是第三方的鏡像站。** APKPure 不是官方，也曾經散布被改過的 app。這個專案不安裝、不執行從那裡拿到的任何東西，只讀位元組找字串；找到的 token 一律對官方 CDN 驗證，所以被改過的檔最多讓這裡「查不到」，不會讓下游下載到假的語言包。

研究過程與其他來源（Steam、Google Play）為什麼不用，見 `docs/superpowers/specs/2026-12-01-apkpure-token-design.md` 與 `docs/research/`。

## 排程

`.github/workflows/token.yml`：

- 每週四 02:50 到 04:10 UTC（臺灣時間 10:50–12:10）每 10 分鐘跑一次，共九次
- 可以手動觸發（Actions → token → Run workflow）；選項 `notify` 是「token 沒變也通知 limbus-translate」
- 沒有新 token 就不產生提交

**APKPure 會比官方晚。** 目前看到的延遲是十幾分鐘到一小時（2026-11-26 那次，檔案 03:51 UTC 才放上去）。排程的九次都太早的那一週，workflow 只會記一個警告（「The newest version is not ready yet」）或什麼都沒發現；這時請晚一點手動觸發一次。臨時修正的版本也是手動觸發。另外，GitHub 的排程常常比表定時間晚幾分鐘到幾十分鐘才開始。

排程只在預設分支上執行；GitHub 也會停用 60 天沒有活動的 repo 的排程。

### 失敗時

workflow 失敗會開一個標題是「token 檢查失敗」的 issue（已經開著就不再開），下一次成功時自動關閉。

通知 limbus-translate 失敗是另一個 issue「通知 limbus-translate 失敗」：這時 token 已經公布，只是對方還不知道，之後的執行查不到新東西也不會再通知，所以它只在「通知成功」的那次執行關閉。修好 secret 後手動執行並勾選 `notify`。

「token 檢查失敗」的常見原因：

| 訊息 | 原因與處理 |
|---|---|
| `no CDN token in the file: neither in … nor in any of the … small files` | 預設的檔與資源包裡所有小檔都沒有 token：遊戲換了存放的方式。要重新找出 token 在哪裡（見下） |
| `the inner archive is compressed` | 包的格式變了，不能再只讀一小段。要改成整包下載 |
| `the CDN does not have this token` | 讀到的 token 在官方 CDN 上不存在（超過 6 小時仍然如此才算失敗） |
| `APKPure serves another file than the version it lists` | APKPure 列出了新版本，但網址送出的是別的檔（超過 6 小時仍然如此才算失敗） |
| `…; the latest-file URL did not help: …` | 版本 API 與備援網址都失敗。訊息前半是 API 的錯誤，後半是備援網址的錯誤 |
| `HTTP 403`、`HTTP 404`、逾時 | APKPure 或官方 CDN 連不上或拒絕；通常重跑就好 |
| `the file changed while it was read` | 讀到一半 APKPure 換了檔；重跑就好 |

重新找 token 在哪裡：下載整包（例如用 [apkeep](https://github.com/EFForg/apkeep) 的 `-d apk-pure`），解開 XAPK 與裡面的 `UnityDataAssetPack.apk`，搜尋 `limbuscompanycdn.org`。

## 指令

```bash
go build -o bin/limbus-token ./cmd/limbus-token
```

```bash
bin/limbus-token latest
```

印出最新版本的 token（已驗證），不寫任何檔：

```
l20261126_CyAvkL3PNEtM8xcoews6 (2026-11-26 03:06:58) from APKPure 1.120.0 (501)
```

```bash
bin/limbus-token update --status status.json
```

把 `status.json` 更新到最新（檔案可以不存在）。印出 `changed: …`、`unchanged: …`、`source updated: …`（同一個 token、換了來源檔）或 `pending: …`（新版本還沒準備好）其中一行。

「還沒準備好」只限三種情況，而且這個版本在 APKPure 上出現不到 6 小時：下載端還沒有檔（回 4xx）、送出的還是前一版的檔（大小與列出的不同）、官方 CDN 還沒有這個 token。這時不改檔、exit 0，下一次再試。其他情況（包裡沒有那個檔、檔裡沒有 token 等）一律是失敗。

兩個指令都可以加：

| 旗標 | 意思 |
|---|---|
| `--json` | 輸出一行 JSON |
| `--timeout 5m` | 整個指令的期限 |
| `--package`、`--api-url`、`--pack`、`--entry`、`--verify-url`、`--latest-url` | 覆寫套件名稱、版本 API、內外層檔名、驗證用的網址（含 `{token}`）、備援網址（含 `{package}`；給空字串就不用備援） |

exit code：0 成功（沒有變化、或新版本還沒準備好，也是 0）、1 用法錯誤或查不到／驗證不過、2 網路或檔案失敗。

## 開發

```bash
gofmt -l . && go vet ./... && go test ./...
```

只用 Go 標準函式庫。測試不連外，假的 APKPure 與 CDN 在 `internal/updatetest`。

| 套件 | 做什麼 |
|---|---|
| `internal/apkpure` | 問版本 API，取出每個版本的下載網址、版本、大小、日期 |
| `internal/rangefile` | 用 HTTP Range 隨機讀取遠端的檔 |
| `internal/xapk` | 讀出 XAPK 內層 zip 的單一檔案 |
| `internal/token` | 從位元組裡找 token；對官方 CDN 驗證 |
| `internal/status` | 讀寫 `status.json` |
| `internal/update` | 把上面串成「查最新的 token」與「更新狀態檔」 |
| `cmd/limbus-token` | 指令 |

## 授權

GPL-3.0，見 `LICENSE`。
