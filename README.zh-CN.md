# gobog

> **已归档 / 停止维护**：本项目已停止维护，个人博客（`https://sbrave.cn`）已迁移至基于社区生态的 [Astro + AstroPaper](https://github.com/sbraveyoung/sbraveyoung.github.io) + Obsidian Enveloppe + Cloudflare Pages / GitHub Pages 双平台部署方案。

[English](./README.md) | **[简体中文](./README.zh-CN.md)**

一个用 Go 写的轻量 Markdown 博客服务器。把它指向一个
[Obsidian](https://obsidian.md/) vault 文件夹（或任何放 `.md` 文件的目录）就能用，
两种运行方式二选一：

- **服务模式**（默认）：起 HTTP / HTTPS 监听，用 `fsnotify` 监控源目录，按需用
  goldmark + 主题渲染页面。
- **静态导出**（`-export <dir>`）：把整站渲染成 `<dir>` 下的静态目录后退出，
  输出可直接丢给 GitHub Pages。

```
Obsidian vault              gobog                       读者
─────────────────────  ─►   ───────────────  ─────────► HTML
   Blog/                    动态 HTTP 服务              （或者）
     post/                  或者                        GitHub Pages
       Hello.md             gobog -export ./dist        （把 dist 推到
       Tech/HTTP.md                                        <user>.github.io）
     pages/about.md
     resource/image/foo.png
```

## 快速开始

```sh
git clone https://github.com/sbraveyoung/gobog
cd gobog
make build                                          # 产出 ./gobog
./gobog -config conf/config.toml                    # 服务模式
./gobog -config conf/config.toml -export ./dist     # 静态导出
```

绑定 `:80` / `:443`（`conf/config.toml` 默认值）需要 root 或
`setcap cap_net_bind_service=+ep ./gobog`。本地开发把 `[http].addr` 改成 `:8080`
之类的高端口即可。

## Vault 目录结构

把 `[blog].source` 指向你想发布的目录。Obsidian 用户一般指到 vault 的某个子目录
（比如 `Vault/Blog/`），这样别的笔记就不会被发布出去。

```
<source>/
├── post/                           文章都放这里
│   ├── Hello.md                    → /post/hello
│   ├── Tech/HTTP.md                → /post/tech/http
│   └── Tech/Networking/TLS.md      → /post/tech/networking/tls
├── pages/                          顶层独立页面
│   ├── about.md                    → /about
│   └── contact.md                  → /contact
├── resource/image/                 图片 / 附件
│   └── diagram.png                 → /image/diagram.png
└── .obsidian/                      跳过（任何点开头的文件 / 目录都跳过）
```

老版本的 `<source>/image/` 仍然作为兜底解析。`post/` 下空目录会被自动从
列表里剔除。

URL 路径来自相对文件路径，每段做 slug 化（小写 + ASCII；纯 CJK 段会回退到稳定的
CRC32 hex，保证 URL 始终可寻址）。

扫描永远是递归的——`[blog].layout` 只控制**新文章的 URL 生成策略**：
`"vault"`（默认）按 slug 化路径生成；`"legacy"` 复刻老 gobog 的
`/post/<crc32(parent)>/<crc32(body)>` 形式（保住已发布站点的 hex URL）。
重复的文章 URL、与分组冲突的 URL 和不安全的 URL 会使扫描报错，避免导出互相覆盖。

扫到缺 `id` / `url` / `title` / `create_time` 的笔记时，扫描器会按既定规则
补齐并**写回 `.md` 文件**——这是 gobog 的产品设计，URL 钉死后即使你把文件
改名或移动也不会变。

## 主题

仓库自带六套统一功能的主题，通过 `[blog].theme = "themes/<name>"` 选择：

| 主题               | 风格                                |
| ------------------ | ----------------------------------- |
| `themes/minimal`   | 默认主题，黑白极简                  |
| `themes/sepia`     | 暖色调，类似纸质阅读体验            |
| `themes/ocean`     | 冷蓝调，安静耐看                    |
| `themes/letter`    | 奶油纸文人风，Newsreader 衬线排版   |
| `themes/press`     | 杂志编辑风，DM Serif Display + 双栏 |
| `themes/tufte`     | 学术笔记风，右侧信息栏 + IBM Plex   |

六套主题在静态导出时共享根目录 `/image/` 附件（避免重复复制），并支持：

- 自动跟随系统深色 / 浅色与手动切换（`localStorage` 持久化）
- 首页 Pagefind 客户端搜索框（`/_pagefind/`）
- 阅读进度条、悬浮目录抽屉（≥ 3 个标题）、代码块复制按钮、按需 MathJax 3 与可选 Giscus 评论
- 移动端适配导航栏与打印样式表

## Front-matter

两条 `---` 之间的 YAML，支持引号、注释、块列表和多行文本；正文中的 `---` 分隔线会被保留。所有字段都可选。

```yaml
---
title: HTTP Protocol
description: 用作 OG 元信息和列表摘要的简短描述
author: smart
create_time: 2026-04-25 09:00:00
tags: [networking, http]               # YAML 列表或 "a, b, c" 形式都可以
cover: hero.png                        # 裸文件名 → /image/hero.png；URL 直通
url: /post/tech/http                   # 覆盖自动生成的 slug
id: stable-id                          # legacy 模式下用作 /post/<id>
publish: false                         # 明确不发表；不写时兼容旧文章默认发表
draft: true                            # 排除在列表之外（除非 include_drafts）
hidden: true                           # 跟 draft 类似，语义上是"暂时下线"
private: true                          # 列出但正文需要 HTTP Basic 认证
pin: true                              # 置顶到所属列表的开头
ai: true                               # → "🤖 AI 辅助"   （truthy 默认）
                                       # ai: generated → "🤖 AI 生成"
                                       # ai: edited    → "🤖 AI 校对"
                                       # ai: claude    → "🤖 claude"   （模型署名，原样显示）
---

正文 markdown。**粗体**、*斜体*、[链接](https://example.com)、围栏代码块、表格、
公式（`$E = mc^2$`）都支持。

Obsidian wikilink 会基于源目录解析：
  [[Note Title]]            → /post/.../note-title
  [[Note Title|alt text]]   → 自定义锚点文本
  [[Note Title#section]]    → 追加 fragment（slug 化）
  ![[diagram.png]]          → <img src="/image/diagram.png">
  ![[diagram.png|caption]]  → 带 alt 文本

无法解析的 [[...]] 会降级为纯文本——永远不会留死链。
```

## URL 路由

| 路径 | 行为 |
| --- | --- |
| `/` | 首页；列出顶级 posts 和 group，带摘要 / 日期 / 阅读时长 / tags |
| `/post/<slug>` | 文章详情页（用 `post.html` 渲染） |
| `/post/<group>` | 分组着陆页（用 `group.html` 渲染，缺失时回落到 `index.html`） |
| `/<page>` | 顶层页面 (`pages/<page>.md`)。用 `post.html` 渲染 |
| `/tag/` | 所有标签列表 |
| `/tag/<name>` | 含该标签的文章列表 |
| `/search?query=<q>` | 内存搜索（标题权重 10 / 标签 5 / 正文 1） |
| `/atom.xml` | Atom 订阅（私密文章过滤掉） |
| `/sitemap.xml` | sitemap |
| `/robots.txt` | robots + sitemap 指针 |
| `/healthz` | 存活探针 |
| `/snippet`, `/snippet/<id>` | gist 风格代码段分享，POST 需登录 |
| `/image/<path>` | 先尝试 `<source>/image/<path>`，再按 basename 在 wiki 索引里找。JPEG/PNG 可加水印 |
| `/css/`, `/js/` | 主题静态资源直通，路径穿越被拒 |
| `/bing_img` | Bing 每日图片代理 |

## 配置（`conf/config.toml`）

```toml
[blog]
domain          = "https://example.com"  # 用于 canonical / atom / sitemap
title, subtitle, description, author     # 站点元信息
theme           = "themes/minimal"       # 或 themes/sepia | themes/ocean
source          = "/path/to/your/Vault/Blog"
layout          = "vault"                # vault（默认）| legacy — 只决定 URL 生成策略；扫描始终递归
exclude_dirs    = []                     # 顶级要跳过的目录名
cname           = "example.com"          # 写入 <export>/CNAME
include_drafts  = false
include_hidden  = false
timezone        = "Asia/Shanghai"        # 可选 IANA 时区，用于 Atom/sitemap；留空按 UTC
feed_limit      = 50                     # Atom 订阅最多条目数（<= 0 默认 50）

[http]
addr            = ":80"
addrs           = ":443"
cert            = ""                     # 文件不存在时只警告，回退到 HTTP
key             = ""
redirect_tls    = false                  # TLS 没加载时自动失效

[auth]
username        = ""                     # 私密文章 + snippet POST 需要
password_hash   = ""                     # printf 'pw' | sha256sum
realm           = "gobog"

[data]
dir             = "./gobog-data"         # snippets/, wm-cache/, backups/

[image]
watermark_text     = ""                  # 设值后启用；只对 JPEG/PNG 生效
watermark_position = "bottom-right"      # top-left|top-right|bottom-left|bottom-right|center

[backup]
enabled         = false
interval        = "1h"                   # Go duration 格式
dir             = ""                     # 默认 <data>/backups
keep            = 7                      # 轮转保留份数
```

## 静态导出 → GitHub Pages

```sh
./gobog -config conf/config.toml -export ./dist
```

输出：

```
dist/
├── index.html
├── about/index.html
├── post/<slug-path>/index.html             # 任意深度
├── tag/<tag>/index.html
├── 404.html
├── atom.xml, sitemap.xml, robots.txt
├── CNAME                                    # 取自 [blog].cname
├── css/, js/, image/<rel-path>
```

这个布局跟 `<user>.github.io` 仓库的形态一致。把 `./dist` 推到你的 Pages 仓库
GitHub Pages 就直接 serve。Obsidian 插件
[`gobog-obsidian`](https://github.com/sbraveyoung/gobog-obsidian) 把
"导出 + git push" 包成命令面板里一条命令。

## 功能一览

- **Markdown**：goldmark + GFM（表格、删除线、autolink、任务列表）
- **Wikilink + 图片嵌入**：解析 Obsidian 风格 `[[...]]` 和 `![[...]]`
- **可见性**：`draft` / `hidden`（不进列表）/ `private`（列出但正文需 auth）/
  `pin`（置顶）
- **AI 标记**：`ai: true` 或 `ai: <model-name>`
- **Hero 图**：`cover: foo.png`，同时充当 `og:image`
- **阅读时长 / 字数 / 浏览量**：在 post meta 条和首页列表都展示
- **搜索**：`/search?query=...`，内存加权打分
- **Atom 订阅 / sitemap / robots / 404**：SEO 全套，静态导出也生成
- **热加载**：`fsnotify` 监控 `[blog].source`，300ms 防抖后整库重扫
- **Snippets**：`POST /snippet`（需 auth）创建 gist 风格分享，GET 走同一个 goldmark 管线
- **图片水印**：可选的 JPEG/PNG 文字水印，按 source mtime + 水印参数做磁盘缓存
- **周期备份**：tar.gz 整个 `[blog].source` 到 `<dir>/gobog-<utc>.tar.gz`，按 `keep` 轮转
- **TLS graceful**：cert 文件不存在时打 warn 日志，照常服务 HTTP；TLS 没加载时
  `redirect_tls` 自动失效
- **路径穿越防护**：`/image/`、`/css/`、`/js/` 同时校验 URL 前缀和文件系统根

## 开发

```sh
go test ./src/... ./cmd/...  # 单元测试
go test -race ./...          # 必须过；多个 handler 共享状态
go vet ./...
go run ./src -config conf/config.toml
make build                   # clean + go build -o gobog ./src
make release                 # 打 release 包到 release/
```

需要 Go 1.25+。测试和包放在一起：

| 包 | 覆盖 |
| --- | --- |
| `src/article` | front-matter 解析、原地重写与规范化稳定性、tag 切分、CJK + ASCII 字数、排序、摘要提取、draft/hidden/private/pin/AI 语义、惰性 HTML 缓存、slugify + hex 回退 |
| `src/blog` | vault 三层嵌套扫描、`_folder.md` 目录继承否决、`.obsidian` 跳过、按 basename 的图片索引、legacy 布局回退、`exclude_dirs`、路由与标签安全校验 |
| `src/server` | wikilink 展开、`urlToFile` 映射、`withoutPrivate` 递归过滤、`safeServeFile` 穿越防护、`requireAuth` 决策矩阵、snippet POST/GET/auth、水印缓存命中、tar 内容 + 轮转、cover URL helper、`findArticle` 精确匹配、TLS 缺证书降级、Atom 条目上限与时区、XSS 转义、6 套主题完整导出 |
| `cmd/frontmatter` | dry-run、库外备份应用、幂等重复执行、非法 YAML 中止 |

测试二进制通过 `os.Args[0]` 后缀 `.test` 自识别，跳过 `config.init()`（不解析 flag、
不读 TOML）和 `blog.init()`（不扫盘、不起 fsnotify）。需要状态的测试自己设置
`config.C` 并调 `blog.Blog.SetForTesting`。

## 项目结构

```
src/
├── main.go              入口 — 内嵌 tzdata，在 Run() 和 Export() 之间分流
├── config/              TOML 加载、flag 解析（-config / -export）
├── article/             Meta + Article + Articles 排序，ParseFile / NormalizeFrontMatter
└── server/
    ├── server.go        HTTP 路由 + 优雅退出循环 + handlers
    ├── render.go        goldmark + wikilink 预处理 + articleView 包装
    ├── feed.go          atom（限制条数 + 时区）+ sitemap + robots
    ├── export.go        静态导出，withoutPrivate 过滤，多主题共享 /image/
    ├── auth.go          HTTP Basic auth helper
    ├── snippets.go      gist 风格 POST + GET handlers
    ├── watermark.go     图片叠加 + 磁盘缓存
    └── backup.go        周期 tar.gz + 轮转

src/blog/                BlogST、WikiIndex、FolderHidden、Reload、fsnotify watcher
cmd/frontmatter/         批量 front-matter 整理工具
themes/                  minimal / sepia / ocean / letter / press / tufte
conf/config.toml         配置示例
dockerfile               多阶段 Go 1.25 → Alpine 容器构建
.github/workflows/       ci.yml（测试/vet/构建）与 build_docker.yml
```

## 架构说明

`main.go` 故意写得很短：

```go
if config.ExportDir != "" {
    server.Export(config.ExportDir)
} else {
    server.Run()
}
```

启动顺序由 Go 的包 init 链驱动：

1. `config.init` 解析 flag + TOML 写到 `config.C`（`go test` 下跳过）。
2. `blog.init` 构造 `blog.Blog`，调一次 `Reload()`；服务模式下还起 fsnotify watcher
   （`go test` 和 export 模式跳过）。
3. `server.Run()`（服务模式）加载 TLS、组装 mux，并在 `SIGINT`/`SIGTERM` 时通过 `http.Server.Shutdown` 优雅退出。

读 `BlogST` 都走带 `RWMutex` 的访问器；`Reload()` 在写锁里整体替换
`articles`/`byTag`/`wiki` 三元组，请求处理只会看到旧或新的完整状态，绝不会看到中间态。

Markdown 渲染按 `*Article` 通过 `sync/atomic.Value` 缓存。热加载会构造新的
`*Article` 指针，所以底层文件改了缓存会自动失效。

## License

MIT（详见 [LICENSE](./LICENSE)）。

## 发布管线

Obsidian 插件同步 Markdown 到源仓库；源仓库通过 `repository_dispatch` 触发博客仓库。博客仓库用 `_gobog.json` 中的 `gobog_ref` 固定渲染器版本，配置 Go 版本时读取 `go.mod`。私有源仓库 checkout 必须使用拥有源仓库 Contents: Read 权限的凭据。Pages 设为 Actions 时，工作流必须上传并部署 Pages artifact，提交 HTML 不会替代这一步。

新文章默认 `draft: true`；写完改为 `draft: false` 再推送。已有文章不改状态。`publish: false`、`draft: true`、`hidden: true` 任意一个都会阻止正常发布；静态导出始终不提供 `private: true` 的正文。取消发表后应重新导出到新的目录并部署。

静态导出只复制公开页面引用的附件，跳过点文件和未引用资源；切换主题时 RSS 保持使用根目录订阅地址。`/archive`、`/tag/` 和每个标签页都会导出。

## 写作、目录隐藏与 front matter 整理

完整操作见 [发布管线手册](docs/publishing-pipeline.zh-CN.md)。在目录中放置 `_folder.md` 并设置 `hidden: true`，即可隐藏目录及子目录；子目录不能覆盖父目录隐藏。控制笔记不会成为文章，独立页面也遵守 draft/publish/hidden/private 开关。导出目录必须为空，避免旧页面残留。

执行 `go run ./cmd/frontmatter -source /path/to/blog -author NAME` 预览整理结果，加入 `-apply -backup /path/to/new-backup` 完整备份后应用。已有正文、URL、ID 和非空日期保留。
