# spike

一次性的試驗，不是最後的設計：確認 GitHub runner 能不能不用帳號從 Google Play 下載 Limbus Company，以及下載到的檔案裡有沒有官方 CDN 的 token。

- `.github/workflows/spike-google-play.yml`：在 runner 上用 goopdl 下載，結果寫到 `results/google-play.md`
- `scan.py`：在下載到的檔案裡找 `limbuscompanycdn.org` 的網址與 token

設計定案後這個資料夾與 workflow 會移除。
