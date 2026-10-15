# CLAUDE.md

先遵守根目錄 @AGENTS.md 的共用規則與專案文件路由。

## gstack 專屬規則

- 網頁瀏覽一律使用 gstack 的 `/browse` skill，不使用 `mcp__claude-in-chrome__*`。
- 使用者的要求符合目前環境提供的 gstack skill 時，依 `AGENTS.md` 的 skill routing 使用該 skill。
- 可用 gstack skills（實際可用仍以目前 session 提供的內容為準）：

  /office-hours, /plan-ceo-review, /plan-eng-review, /plan-design-review, /design-consultation, /design-shotgun, /design-html, /review, /ship, /land-and-deploy, /canary, /benchmark, /browse, /connect-chrome, /qa, /qa-only, /design-review, /setup-browser-cookies, /setup-deploy, /setup-gbrain, /retro, /investigate, /document-release, /document-generate, /codex, /cso, /autoplan, /plan-devex-review, /devex-review, /careful, /freeze, /guard, /unfreeze, /gstack-upgrade, /learn, /context-save, /context-restore, /spec
