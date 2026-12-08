package server

import (
	"bytes"
	"fmt"
	stdhtml "html"
	"html/template"
	"net/url"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	articlepkg "github.com/sbraveyoung/gobog/src/article"
	"github.com/sbraveyoung/gobog/src/blog"
	"github.com/sbraveyoung/gobog/src/config"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
)

var mdRenderer = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	goldmark.WithRendererOptions(
		html.WithXHTML(),
		html.WithUnsafe(),
	),
)

// Wikilink syntax (Obsidian):
//
//	[[Page Title]]                  → link to a note titled "Page Title"
//	[[Page Title|display text]]     → link with custom anchor text
//	[[Page Title#section]]          → fragment after the path is appended
//	![[image.png]]                  → embed an image
//	![[note]]                       → embed of another note (rendered as link;
//	                                  full inlining is intentionally out of scope)
//
// We pre-process the markdown text before handing it to goldmark so this
// stays decoupled from goldmark internals. Order matters: ![[ must be matched
// before [[ to avoid eating the inner brackets.
var (
	embedRE    = regexp.MustCompile(`!\[\[([^\]\n]+)\]\]`)
	wikilinkRE = regexp.MustCompile(`\[\[([^\]\n]+)\]\]`)
)

// renderArticleHTML returns the cached HTML for an article, rendering it on
// demand the first time. Wikilinks and image embeds are expanded against the
// blog's wiki index. Math blocks are stashed before goldmark and restored
// afterwards so backslash row separators (`\\` in `\begin{matrix}…\end{matrix}`)
// survive intact for client-side MathJax.
func renderArticleHTML(article *articlepkg.Article) (string, error) {
	if cached, ok := article.CachedHTML(); ok {
		return cached, nil
	}
	src := append([]byte(nil), article.Content...)
	src = expandWikilinks(src, blog.Blog.Wiki())

	src, mathStash := protectMath(src)

	var buf bytes.Buffer
	doc := mdRenderer.Parser().Parse(text.NewReader(src))
	removeUnpublishedLinks(doc, article.URL)
	if err := mdRenderer.Renderer().Render(&buf, src, doc); err != nil {
		return "", fmt.Errorf("render %q: %w", article.URL, err)
	}
	out := normalizeAssetLinks(restoreMath(buf.String(), mathStash))

	article.StoreHTML(out)
	return out, nil
}

// Export flattens the canonical resource/image prefix into /image. Keep
// wikilinks and regular Markdown images on that same host-independent URL.
func assetURL(rel string) string {
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "./")
	rel = strings.TrimPrefix(rel, "resource/image/")
	rel = strings.TrimPrefix(rel, "image/")
	return (&url.URL{Path: "/image/" + rel}).String()
}

var assetAttrRE = regexp.MustCompile(`(src|href)="([^"]+)"`)

func normalizeAssetLinks(content string) string {
	return assetAttrRE.ReplaceAllStringFunc(content, func(m string) string {
		parts := assetAttrRE.FindStringSubmatch(m)
		u, err := url.Parse(stdhtml.UnescapeString(parts[2]))
		if err != nil || u.IsAbs() || u.Host != "" || !isImageRef(u.Path) {
			return m
		}
		p := strings.TrimLeft(pathpkg.Clean(u.Path), "./")
		if strings.HasPrefix(p, "resource/image/") || strings.HasPrefix(p, "image/") {
			u.Path, _ = url.PathUnescape(assetURL(p))
		} else if rel := blog.Blog.Wiki().ResolveImage(filepath_Base(u.Path)); rel != "" {
			canonical, _ := url.Parse(assetURL(rel))
			u.Path = canonical.Path
		} else {
			return m
		}
		// RawPath from the old URL must not override the canonical path.
		u.RawPath = ""
		return parts[1] + `="` + stdhtml.EscapeString(u.String()) + `"`
	})
}

// Block-level math: $$...$$ across multiple lines, and the LaTeX
// \[...\] form. Inline $...$ is intentionally NOT swapped — too many
// false positives on prose containing $ (shell snippets, currency).
// Authors who want inline math can use \(...\) which is also captured.
var (
	mathBlockRE   = regexp.MustCompile(`(?s)\$\$.*?\$\$`)
	mathParenRE   = regexp.MustCompile(`(?s)\\\(.*?\\\)`)
	mathBracketRE = regexp.MustCompile(`(?s)\\\[.*?\\\]`)
)

// protectMath replaces each math block with an opaque ASCII token so
// goldmark's backslash / underscore handling doesn't mangle the LaTeX
// inside. The mapping is returned so restoreMath can put the originals
// back into the rendered HTML.
//
// Token format: `xxMATHJAXBLOCK<n>ENDxx`. Plain ASCII so goldmark passes
// it through unchanged, distinctive enough to be impossibly-rare in
// natural prose. Two `x` letters at each end keep goldmark from
// treating any single character as syntactically meaningful.
func parseFence(line []byte) (byte, int, []byte, bool) {
	i := 0
	for i < 3 && i < len(line) && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0, nil, false
	}
	ch := line[i]
	j := i
	for j < len(line) && line[j] == ch {
		j++
	}
	if j-i < 3 {
		return 0, 0, nil, false
	}
	return ch, j - i, line[j:], true
}

func matchExactBackticks(line []byte, from, markerLen int) int {
	pos := from
	for pos < len(line) {
		idx := bytes.IndexByte(line[pos:], '`')
		if idx < 0 {
			return -1
		}
		start := pos + idx
		end := start
		for end < len(line) && line[end] == '`' {
			end++
		}
		if end-start == markerLen {
			return end
		}
		pos = end
	}
	return -1
}

// transformOutsideCode applies fn only to prose segments outside fenced code
// blocks and inline code spans so wikilinks and math tokens inside code stay intact.
func transformOutsideCode(src []byte, fn func([]byte) []byte) []byte {
	var out, prose bytes.Buffer
	flush := func() {
		if prose.Len() > 0 {
			out.Write(fn(prose.Bytes()))
			prose.Reset()
		}
	}
	var fenceChar byte
	fenceLen := 0
	for _, line := range bytes.SplitAfter(src, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		if fenceLen > 0 {
			out.Write(line)
			if ch, n, rest, ok := parseFence(line); ok && ch == fenceChar && n >= fenceLen && len(bytes.TrimSpace(rest)) == 0 {
				fenceChar, fenceLen = 0, 0
			}
			continue
		}
		if ch, n, rest, ok := parseFence(line); ok && (ch == '~' || !bytes.ContainsRune(rest, '`')) {
			flush()
			fenceChar, fenceLen = ch, n
			out.Write(line)
			continue
		}
		pos := 0
		for pos < len(line) {
			rel := bytes.IndexByte(line[pos:], '`')
			if rel < 0 {
				prose.Write(line[pos:])
				break
			}
			start := pos + rel
			prose.Write(line[pos:start])
			end := start
			for end < len(line) && line[end] == '`' {
				end++
			}
			closeEnd := matchExactBackticks(line, end, end-start)
			if closeEnd < 0 {
				prose.Write(line[start:end])
				pos = end
				continue
			}
			flush()
			out.Write(line[start:closeEnd])
			pos = closeEnd
		}
	}
	flush()
	return out.Bytes()
}

func protectMath(src []byte) ([]byte, map[string]string) {
	stash := make(map[string]string)
	i := 0
	repl := func(m []byte) []byte {
		key := fmt.Sprintf("xxMATHJAXBLOCK%dENDxx", i)
		i++
		stash[key] = string(m)
		return []byte(key)
	}
	out := transformOutsideCode(src, func(chunk []byte) []byte {
		chunk = mathBlockRE.ReplaceAllFunc(chunk, repl)
		chunk = mathBracketRE.ReplaceAllFunc(chunk, repl)
		return mathParenRE.ReplaceAllFunc(chunk, repl)
	})
	return out, stash
}

func restoreMath(html string, stash map[string]string) string {
	for k, v := range stash {
		// The token survives literally through goldmark — no escaping
		// needed for replacement.
		html = strings.ReplaceAll(html, k, v)
	}
	return html
}

// expandWikilinks rewrites Obsidian-style [[...]] / ![[...]] tokens into
// vanilla markdown links and HTML <img> tags using the wiki index. Unresolved
// wikilinks are left as plain text (display text if provided, else the raw
// target) so a missing note doesn't break rendering.
func expandWikilinks(src []byte, wiki *blog.WikiIndex) []byte {
	return transformOutsideCode(src, func(chunk []byte) []byte {
		chunk = embedRE.ReplaceAllFunc(chunk, func(m []byte) []byte {
			inner := string(embedRE.FindSubmatch(m)[1])
			target, alt := splitWikilink(inner)
			if isImageRef(target) {
				path := wiki.ResolveImage(filepath_Base(target))
				if path == "" {
					return []byte(htmlEscape(alt))
				}
				return []byte(fmt.Sprintf(`<img src="%s" alt="%s">`, stdhtml.EscapeString(assetURL(path)), stdhtml.EscapeString(alt)))
			}
			// Note embeds aren't fully inlined; render as a link instead.
			if u := wiki.ResolveNote(target); u != "" {
				return []byte(fmt.Sprintf("[%s](%s)", escapeMD(alt), u))
			}
			return []byte(escapeMD(alt))
		})

		chunk = wikilinkRE.ReplaceAllFunc(chunk, func(m []byte) []byte {
			inner := string(wikilinkRE.FindSubmatch(m)[1])
			target, display := splitWikilink(inner)
			base, frag := splitFragment(target)
			if u := wiki.ResolveNote(base); u != "" {
				if frag != "" {
					u = u + "#" + slugFragment(frag)
				}
				return []byte(fmt.Sprintf("[%s](%s)", escapeMD(display), u))
			}
			return []byte(escapeMD(display))
		})
		return chunk
	})
}

func splitWikilink(s string) (target, display string) {
	if i := strings.Index(s, "|"); i >= 0 {
		return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:])
	}
	t := strings.TrimSpace(s)
	return t, t
}

func splitFragment(s string) (base, frag string) {
	if i := strings.Index(s, "#"); i >= 0 {
		return s[:i], s[i+1:]
	}
	return s, ""
}

func slugFragment(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), " ", "-"))
}

func isImageRef(name string) bool {
	lower := strings.ToLower(name)
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".bmp", ".avif"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func filepath_Base(p string) string {
	// Use forward slashes since Obsidian wikilinks always use /.
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// escapeMD escapes characters that would otherwise break out of an inline
// markdown link's display text.
func escapeMD(s string) string {
	return strings.NewReplacer("[", `\[`, "]", `\]`).Replace(s)
}

// tmplTime wraps Article.CreateTime (a string from YAML front-matter) so
// templates can either print it verbatim (`{{.CreateTime}}`) OR format it
// (`{{.CreateTime.Format "2006-01-02"}}`). It is a string-kind type rather
// than a struct so `{{ if .CreateTime }}` keeps treating an empty value as
// false — a struct would always be truthy and would render an empty `<span>`
// in themes that gate display on `{{ if .CreateTime }}`.
type tmplTime string

// Format parses the underlying YAML front-matter timestamp with the canonical
// `2006-01-02 15:04:05` layout, then re-emits it via Go's time.Format. If the
// stored value doesn't parse (legacy posts, missing front-matter), Format
// falls back to the raw string so the page still renders.
func (t tmplTime) Format(layout string) string {
	s := string(t)
	if s == "" {
		return ""
	}
	p, err := time.Parse(articlepkg.TIME_LAYOUT, s)
	if err != nil {
		return s
	}
	return p.Format(layout)
}

// SiteMeta is the bundle every page needs in its header / footer: the blog
// title, top-level pages for nav, the configured author, etc. Built fresh
// per request from the live blog state so a content reload picks up new
// pages without restart.
type SiteMeta struct {
	Title       string
	Subtitle    string
	Description string
	Author      string
	Domain      string
	Year        int
	Pages       articlepkg.Articles // top-level pages for the site nav
	Projects    []ProjectMeta       // optional external/project links rendered on the homepage
	Comments    CommentsMeta        // empty struct when comments are disabled
}

// ProjectMeta is the template-safe representation of a configured homepage
// project link. Only http(s) URLs and single-slash relative paths are accepted.
type ProjectMeta struct {
	Name        string
	URL         string
	Description string
	Tag         string
	External    bool
}

func newProjectMetas() []ProjectMeta {
	raw := config.C.Blog.Projects
	if len(raw) == 0 {
		return nil
	}
	out := make([]ProjectMeta, 0, len(raw))
	for _, p := range raw {
		name := strings.TrimSpace(p.Name)
		u := strings.TrimSpace(p.URL)
		if name == "" || u == "" {
			continue
		}
		lower := strings.ToLower(u)
		external := false
		switch {
		case strings.HasPrefix(lower, "https://"), strings.HasPrefix(lower, "http://"):
			external = true
		case strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//"):
			external = false
		default:
			continue
		}
		out = append(out, ProjectMeta{
			Name:        name,
			URL:         u,
			Description: strings.TrimSpace(p.Description),
			Tag:         strings.TrimSpace(p.Tag),
			External:    external,
		})
	}
	return out
}

// CommentsMeta mirrors config.CommentsConfig but is template-friendly
// (Enabled stays bool; everything else is string so templates can do
// {{ .Site.Comments.Repo }} without type fiddling). Sensible defaults
// fill in for empty mapping / input_position / reactions so users can
// leave those blank in the config.
type CommentsMeta struct {
	Enabled          bool
	Provider         string
	Repo             string
	RepoID           string
	Category         string
	CategoryID       string
	Mapping          string
	ReactionsEnabled string
	InputPosition    string
}

func newCommentsMeta() CommentsMeta {
	c := config.C.Comments
	if !c.Enabled {
		return CommentsMeta{}
	}
	mapping := c.Mapping
	if mapping == "" {
		mapping = "pathname"
	}
	reactions := c.ReactionsEnabled
	if reactions == "" {
		reactions = "1"
	}
	input := c.InputPosition
	if input == "" {
		input = "bottom"
	}
	provider := c.Provider
	if provider == "" {
		provider = "giscus"
	}
	return CommentsMeta{
		Enabled:          true,
		Provider:         provider,
		Repo:             c.Repo,
		RepoID:           c.RepoID,
		Category:         c.Category,
		CategoryID:       c.CategoryID,
		Mapping:          mapping,
		ReactionsEnabled: reactions,
		InputPosition:    input,
	}
}

func newSiteMeta() SiteMeta {
	return SiteMeta{
		Title:       blog.Blog.Name,
		Subtitle:    blog.Blog.SubName,
		Description: blog.Blog.Description,
		Author:      blog.Blog.Author,
		Domain:      blog.Blog.Domain,
		Year:        time.Now().Year(),
		Pages:       blog.Blog.Articles(blog.BlogTypes["page"]),
		Projects:    newProjectMetas(),
		Comments:    newCommentsMeta(),
	}
}

// indexView is what the home template receives. SiteMeta lives under .Site so
// templates can disambiguate from per-page metadata (group titles, etc.).
// Several fields below (Tag/Group/Articles/Year/Now/Feature/Digest/Rest/AllTags)
// exist purely so the newer themes (letter / tufte / press) compile against
// the same view as the minimal/ocean/sepia themes — without them, switching
// to a "design-canvas" theme would crash the renderer with
// `can't evaluate field <name> in type server.indexView`.
type indexView struct {
	Site   SiteMeta
	Groups articlepkg.Articles

	Tag      string
	Group    string
	Articles []*postCardView
	Year     int
	Now      time.Time
	Feature  *postCardView
	Digest   []*postCardView
	Rest     []*postCardView
	AllTags  []TagCount
}

// TagCount is the {Name, Count} pair the tufte theme iterates over for its
// tag cloud. Exposed by name so templates can keep `{{.Name}} {{.Count}}`.
type TagCount struct {
	Name  string
	Count int
}

// postCardView wraps an *Article for the flat post-feed views that
// letter / tufte / press templates iterate over. The raw Article only
// exposes Is{Pinned,Private,AI} methods + a `Cover` raw string, but the
// new themes use field-style `.Pinned`, `.AI`, `.CoverURL`, etc. The
// wrapper keeps the article's own fields/methods reachable via embedding
// so existing accessors like `.Title`, `.Summary`, `.ReadingTimeMin`
// continue to work unchanged.
//
// CreateTime shadows the embedded Article.CreateTime (a plain string) with
// a tmplTime so `{{.CreateTime.Format "2006-01-02"}}` works in
// letter/press/tufte; minimal/ocean/sepia keep working because tmplTime
// renders as its underlying string under `{{.CreateTime}}`.
//
// ViewCount stays at 0 — the view-count subsystem was retired but
// some themes still reference `{{ if .ViewCount }}`, and a missing
// field would crash the renderer instead of just being falsy.
type postCardView struct {
	*articlepkg.Article
	CreateTime tmplTime
	Pinned     bool
	Private    bool
	AI         bool
	AILabel    string
	CoverURL   string
	ViewCount  int
}

func newPostCardView(a *articlepkg.Article) *postCardView {
	return &postCardView{
		Article:    a,
		CreateTime: tmplTime(a.CreateTime),
		Pinned:     a.IsPinned(),
		Private:    a.IsPrivate(),
		AI:         a.IsAI(),
		AILabel:    a.AILabel(),
		CoverURL:   coverURL(a.Cover),
	}
}

func newPostCardViews(list articlepkg.Articles) []*postCardView {
	out := make([]*postCardView, 0, len(list))
	for _, a := range list {
		out = append(out, newPostCardView(a))
	}
	return out
}

func newIndexView(groups articlepkg.Articles) indexView {
	site := newSiteMeta()
	posts := flattenPosts(groups)
	now := time.Now()

	cards := newPostCardViews(posts)

	var feature *postCardView
	var digest, rest []*postCardView
	if len(cards) > 0 {
		feature = cards[0]
		tail := cards[1:]
		n := 3
		if len(tail) < n {
			n = len(tail)
		}
		digest = tail[:n]
		rest = tail[n:]
	}

	allTags := publicTagCounts()

	return indexView{
		Site:     site,
		Groups:   groups,
		Articles: cards,
		Year:     now.Year(),
		Now:      now,
		Feature:  feature,
		Digest:   digest,
		Rest:     rest,
		AllTags:  allTags,
	}
}

// newGroupAsIndexView builds an indexView for the renderGroup / exportPosts
// / exportTags fallback path when the active theme has no group.html and we
// have to reuse index.html. letter / press / tufte iterate
// .Articles / .Feature / .Digest / .Rest in their index template and switch
// on .Tag / .Group for the page header, so a plain groupView would crash
// with "can't evaluate field <name> in type server.groupView".
//
// .Tag is set when the group's URL starts with `/tag/`; otherwise .Group
// gets the group's Title (which is the series name for sub-listings or
// `"Search: <q>"` for search results).
func publicTagCounts() []TagCount {
	tags := blog.Blog.Tags()
	allTags := make([]TagCount, 0, len(tags))
	for _, t := range tags {
		if n := len(withoutPrivate(blog.Blog.PostsByTag(t))); n > 0 {
			allTags = append(allTags, TagCount{Name: t, Count: n})
		}
	}
	return allTags
}

func newGroupAsIndexView(group *articlepkg.Article, list articlepkg.Articles) indexView {
	site := newSiteMeta()
	var posts articlepkg.Articles
	if group != nil && group.URL != "/archive" && !strings.HasPrefix(group.URL, "/tag/") && blog.IsSequentialSeries(list) {
		posts = collectLeafPosts(list)
	} else {
		posts = flattenPosts(list)
	}
	now := time.Now()
	cards := newPostCardViews(posts)

	var feature *postCardView
	var digest, rest []*postCardView
	if len(cards) > 0 {
		feature = cards[0]
		tail := cards[1:]
		n := 3
		if len(tail) < n {
			n = len(tail)
		}
		digest = tail[:n]
		rest = tail[n:]
	}

	allTags := publicTagCounts()

	v := indexView{
		Site:     site,
		Groups:   list,
		Articles: cards,
		Year:     now.Year(),
		Now:      now,
		Feature:  feature,
		Digest:   digest,
		Rest:     rest,
		AllTags:  allTags,
	}
	if group != nil {
		if strings.HasPrefix(group.URL, "/tag/") {
			v.Tag = strings.TrimPrefix(group.URL, "/tag/")
		} else {
			v.Group = group.Title
		}
	}
	return v
}

// flattenPosts walks a group tree and returns every leaf article, sorted by
// pinned-first then create_time descending. Themes that present a flat
// "article feed" (letter / tufte / press) iterate over this.
func collectLeafPosts(list articlepkg.Articles) articlepkg.Articles {
	var out articlepkg.Articles
	var walk func(articlepkg.Articles)
	walk = func(items articlepkg.Articles) {
		for _, a := range items {
			if len(a.SubArticle) == 0 {
				out = append(out, a)
			} else {
				walk(a.SubArticle)
			}
		}
	}
	walk(list)
	return out
}

func flattenPosts(list articlepkg.Articles) articlepkg.Articles {
	out := collectLeafPosts(list)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].IsPinned() != out[j].IsPinned() {
			return out[i].IsPinned()
		}
		return out[i].CreateTime > out[j].CreateTime
	})
	return out
}

// groupView is what group.html receives for a group landing page (a series,
// a tag, search results, etc.). GroupTitle + GroupURL describe the group
// itself; List is what to enumerate.
type groupView struct {
	Site       SiteMeta
	GroupTitle string
	GroupURL   string
	List       articlepkg.Articles
}

func newGroupView(group *articlepkg.Article, list articlepkg.Articles) groupView {
	v := groupView{Site: newSiteMeta(), List: list}
	if group != nil {
		v.GroupTitle = group.Title
		v.GroupURL = group.URL
	}
	return v
}

// articleView wraps an article for template rendering. Embedding *Article
// lets templates keep using {{.Title}}, {{.URL}}, etc. while we shadow Parse
// with a per-request value (avoids racing on Article.Parse across goroutines).
//
// CreateTime shadows the embedded string so themes that call
// `{{.CreateTime.Format "2006-01-02"}}` (letter / press / tufte) work; the
// underlying tmplTime still renders as the raw string for themes that just
// do `{{.CreateTime}}` (minimal / ocean / sepia).
//
// ViewCount stays at 0 — the view-count subsystem was retired but
// letter / press / tufte post.html templates still reference
// `{{ if .ViewCount }}`, and a missing field would crash the renderer
// instead of just being falsy.
//
// .Site holds the site-wide bundle so post.html can build the same header /
// footer as index.html without re-fetching globals.
type articleView struct {
	*articlepkg.Article
	Site        SiteMeta
	Parse       template.HTML
	Domain      string
	Canonical   string
	SiteTitle   string
	Description string
	CreateTime  tmplTime
	Pinned      bool
	Private     bool
	AI          bool
	AILabel     string
	CoverURL    string
	OGImage     string
	IsNotFound  bool
	ViewCount   int
	Year        int
}

func newArticleView(a *articlepkg.Article, parse, domain string) articleView {
	desc := a.Summary
	if desc == "" {
		desc = a.Description
	}
	site := newSiteMeta()
	if domain == "" {
		domain = site.Domain
	}
	cover := coverURL(a.Cover)
	return articleView{
		Article:     a,
		Site:        site,
		Parse:       template.HTML(parse),
		Domain:      domain,
		Canonical:   domain + a.URL,
		SiteTitle:   a.Title,
		Description: desc,
		CreateTime:  tmplTime(a.CreateTime),
		Pinned:      a.IsPinned(),
		Private:     a.IsPrivate(),
		AI:          a.IsAI(),
		AILabel:     a.AILabel(),
		CoverURL:    cover,
		OGImage:     absoluteOGImage(domain, cover),
		Year:        site.Year,
	}
}

// coverURL turns a front-matter `cover:` value into a usable URL. Absolute
// URLs (http(s)://, /...) pass through unchanged; relative paths strip any
// resource/image or image prefix cleanly via assetURL.
func coverURL(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "/") {
		return v
	}
	return assetURL(v)
}

func absoluteOGImage(domain, cover string) string {
	if cover == "" {
		return ""
	}
	if strings.HasPrefix(cover, "/") && domain != "" {
		return strings.TrimRight(domain, "/") + cover
	}
	return cover
}

// Keep the authored label and formatting, but do not emit dead links to
// withheld notes. Unknown URLs remain links so the export checker catches typos.
func removeUnpublishedLinks(doc ast.Node, articleURL string) {
	links := []*ast.Link{}
	base, _ := url.Parse(strings.TrimRight(articleURL, "/") + "/")
	domain, _ := url.Parse(config.C.Blog.Domain)
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		link, ok := n.(*ast.Link)
		if !entering || !ok {
			return ast.WalkContinue, nil
		}
		target, err := url.Parse(string(link.Destination))
		if err != nil {
			return ast.WalkContinue, nil
		}
		if target.Host != "" && (domain == nil || target.Host != domain.Host) {
			return ast.WalkContinue, nil
		}
		if target.Scheme != "" && target.Scheme != "http" && target.Scheme != "https" {
			return ast.WalkContinue, nil
		}
		route := target.Path
		if target.Host == "" && base != nil {
			route = base.ResolveReference(target).Path
		}
		if blog.Blog.IsUnpublishedURL(route) {
			links = append(links, link)
		}
		return ast.WalkContinue, nil
	})
	for _, link := range links {
		parent := link.Parent()
		if parent == nil {
			continue
		}
		for child := link.FirstChild(); child != nil; {
			next := child.NextSibling()
			link.RemoveChild(link, child)
			parent.InsertBefore(parent, link, child)
			child = next
		}
		parent.RemoveChild(parent, link)
	}
}
