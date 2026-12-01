# Architecture notes

Single document summarizing how the four repos hang together and where
the rough edges still are. Updated whenever the layout changes.

```
┌─ Obsidian vault (local / mobile) ──┐    ┌─ sbraveyoung/blog (private) ─────┐
│  Blog/                             │    │  .                               │
│    post/                           │    │  ├─ post/                        │
│    pages/                          │ ◄──┤  ├─ pages/                       │
│    resource/image/                 │    │  ├─ resource/image/              │
│  ┌───────────────────────────────┐ │    │  └─ _folder.md                   │
│  │ gobog-obsidian plugin (0.6.x) │ │    └────────────────┬─────────────────┘
│  │   • desktop: Git + preview    │ │                     │
│  │   • mobile: GitHub Git DB API │ ├──►                  │ push to master
│  │   • WeChat draft (desktop)    │ │                     │ → repository_dispatch
│  │   • deploy status echo        │ │                     │   (event=blog-update)
│  └───────────────────────────────┘ │                     ▼
└────────────────────────────────────┘    ┌─ sbraveyoung/sbraveyoung.github.io ┐
                                          │  .github/workflows/deploy.yml:     │
                                          │    1. checkout blog (GH_PAT) +     │
                                          │       gobog (pinned gobog_ref)     │
                                          │    2. go test & vet & build gobog  │
                                          │    3. gobog -export _dist          │
                                          │    4. check-export.py + pagefind   │
                                          │    5. upload-pages-artifact        │
                                          │    6. deploy-pages (no Git commit) │
                                          │  .github/workflows/linkcheck.yml:  │
                                          │    weekly render + external check  │
                                          │  _gobog.json controls theme, TZ,   │
                                          │  comments, brand & gobog_ref       │
                                          └────────────────────────────────────┘
                                                       │
                                                       ▼  GitHub Pages
                                                 https://sbrave.cn
```

## What lives where

| Repo                              | Role                                                                | Owner   |
| --------------------------------- | ------------------------------------------------------------------- | ------- |
| `sbraveyoung/blog`                | Markdown source (authoritative, private).                           | human   |
| `sbraveyoung/gobog`               | Go renderer + 6 unified themes + `cmd/frontmatter`.                 | human   |
| `sbraveyoung/gobog-obsidian`      | Obsidian plugin: desktop Git & mobile GitHub API sync, metadata, audit, WeChat draft. | human |
| `sbraveyoung/sbraveyoung.github.io` | Site config (`_gobog.json`), CI workflows, export verification; Pages deployed via artifact. | machine/config |

## Source-of-truth rules

- **Content** flows: vault → private `blog` repo → Pages artifact. Deploy
  never commits generated HTML back to `sbraveyoung.github.io`. The
  Obsidian plugin's pull (desktop Git fast-forward or mobile GitHub API
  three-way pull) brings upstream `blog` changes back to the vault.
- **URLs** are owned by `front-matter url:`. Once a note has it, gobog
  never rewrites it. Don't change a published note's URL casually —
  external links break.
- **Theme + brand + renderer pin** live in `sbraveyoung.github.io`'s `_gobog.json`.
  Changing them is a commit on `sbraveyoung.github.io`, not `blog`.
- **Comments** are off by default (giscus). Configure in `_gobog.json`.

## Resolved architectural issues & current status

1. **Client-side search across all themes.** **Done.** Deploy builds
   `/_pagefind/` for primary article routes (`data-pagefind-body`) and all
   six themes (`minimal`, `sepia`, `ocean`, `letter`, `press`, `tufte`)
   integrate Pagefind search UI, Giscus comments, reading progress, floating
   TOC, and code copy.
2. **Atom feed bounds & timezone.** **Done.** `buildAtomFeed` sorts newest-first,
   caps entries via `[blog].feed_limit` (default `50`), and interprets dates
   using configurable `[blog].timezone` (UTC fallback when unset).
3. **Static export image deduplication.** **Done.** Non-default themes under
   `/__themes/<name>/` reference shared `/image/...` paths at root instead of
   duplicating the image tree 6 times in the Pages artifact.
4. **Automated link checker.** **Done.** Weekly `.github/workflows/linkcheck.yml`
   renders `_dist` using the pinned renderer + `_gobog.json` and scans primary
   rendered HTML for dead external `http(s)://` links.
5. **Standard-library logging & graceful shutdown.** **Done.** Replaced
   `beego/logs` and `gracehttp` with `log/slog` and `http.Server.Shutdown`,
   and removed legacy `views.go` / `themes/simple/`.
6. **WeChat IP whitelist friction.** Every desktop machine running WeChat draft
   push still needs its egress IP whitelisted in the MP console.
7. **Partial PR preview.** `sbraveyoung/blog` has a dry-render preview workflow
   surfacing dead-link/asset annotations; a hosted per-PR preview URL remains
   optional.
8. **GH_PAT single point of failure.** Both `blog` dispatch and `github.io`
   private source checkout still use `GH_PAT`. See `docs/AUTH.md` in
   `sbraveyoung.github.io` for the GitHub App migration path.
