package server

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	stdhtml "html"
	"html/template"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strings"

	articlepkg "github.com/sbraveyoung/gobog/src/article"
	"github.com/sbraveyoung/gobog/src/blog"
	"github.com/sbraveyoung/gobog/src/config"
)

// Export renders the entire site as static HTML/XML into outDir. Layout matches
// the gobog HTTP routes one-for-one so the result is drop-in compatible with
// GitHub Pages repos like sbraveyoung/sbraveyoung.github.io:
//
//	outDir/
//	├── index.html
//	├── about/index.html
//	├── post/<id>/index.html              (leaf post)
//	├── post/<id>/index.html              (group landing)
//	├── post/<id>/<sub>/index.html        (sub post)
//	├── tag/<tag>/index.html
//	├── 404.html
//	├── atom.xml
//	├── sitemap.xml
//	├── robots.txt
//	├── CNAME                            (if [blog].cname is set)
//	├── css/...                          (copied from theme)
//	├── js/...                           (copied from theme)
//	└── image/...                        (copied from blog source/image)
func Export(outDir string) error {
	if outDir == "" {
		return fmt.Errorf("export dir is empty")
	}
	if entries, err := os.ReadDir(outDir); err == nil && len(entries) != 0 {
		return fmt.Errorf("export directory %s must be empty; use a fresh output directory to avoid retaining unpublished pages", outDir)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", outDir, err)
	}

	if err := exportIndex(outDir); err != nil {
		return err
	}
	if err := exportPages(outDir); err != nil {
		return err
	}
	if err := exportPosts(outDir); err != nil {
		return err
	}
	if err := exportTags(outDir); err != nil {
		return err
	}
	if err := exportCollection(outDir, "/archive", "Archive", withoutPrivate(blog.Blog.AllPosts())); err != nil {
		return err
	}
	if err := exportFeeds(outDir); err != nil {
		return err
	}
	if err := exportNotFound(outDir); err != nil {
		return err
	}
	if err := copyAssets(outDir); err != nil {
		return err
	}
	if err := writeCNAME(outDir); err != nil {
		return err
	}
	// Per-theme exports so the switcher button works on a static host.
	// Each non-default theme lands at outDir/__themes/<name>/ with all
	// internal absolute paths rewritten to live under that prefix.
	if err := exportAllThemes(outDir); err != nil {
		return err
	}

	slog.Info("export complete", "dir", outDir)
	return nil
}

// exportAllThemes renders the whole site once per available theme into
// outDir/__themes/<name>/, then writes the manifest + theme-switcher script
// at the root so the front-end button works offline. The default theme keeps
// its position at outDir/ — no duplicate copy.
func exportAllThemes(outDir string) error {
	themes := availableThemes()
	defaultName := filepath.Base(filepath.Clean(config.C.Blog.Theme))
	parent := filepath.Dir(filepath.Clean(config.C.Blog.Theme))

	// Root manifest + switcher script. Browsers fetch these from / no matter
	// which theme directory the visitor is currently viewing.
	if err := writeThemeManifest(filepath.Join(outDir, "__themes.json"), themes, defaultName, ""); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(outDir, "__theme-switcher.js"), []byte(themeSwitcherJS)); err != nil {
		return err
	}

	// Only one theme available? Nothing more to do — the switcher itself
	// already gates on `themes.length >= 2`.
	if len(themes) < 2 {
		return nil
	}

	saved := config.C.Blog.Theme
	defer func() { config.C.Blog.Theme = saved }()

	for _, name := range themes {
		if name == defaultName {
			continue
		}
		themeDir := filepath.Join(parent, name)
		themeOut := filepath.Join(outDir, "__themes", name)
		config.C.Blog.Theme = themeDir

		if err := exportIndex(themeOut); err != nil {
			return fmt.Errorf("export theme %q index: %w", name, err)
		}
		if err := exportPages(themeOut); err != nil {
			return fmt.Errorf("export theme %q pages: %w", name, err)
		}
		if err := exportPosts(themeOut); err != nil {
			return fmt.Errorf("export theme %q posts: %w", name, err)
		}
		if err := exportTags(themeOut); err != nil {
			return fmt.Errorf("export theme %q tags: %w", name, err)
		}
		if err := exportCollection(themeOut, "/archive", "Archive", withoutPrivate(blog.Blog.AllPosts())); err != nil {
			return err
		}
		if err := exportNotFound(themeOut); err != nil {
			return fmt.Errorf("export theme %q 404: %w", name, err)
		}

		// Copy this theme's own CSS/JS so the prefixed HTML can reach them.
		for _, sub := range []string{"css", "js"} {
			src := filepath.Join(themeDir, sub)
			if fi, err := os.Stat(src); err == nil && fi.IsDir() {
				if err := copyTree(src, filepath.Join(themeOut, sub)); err != nil {
					return fmt.Errorf("copy theme %q %s: %w", name, sub, err)
				}
			}
		}

		// Each theme subdir advertises its own manifest so the switcher
		// renders "active" correctly even when JS detection lags.
		if err := writeThemeManifest(filepath.Join(themeOut, "__themes.json"), themes, defaultName, name); err != nil {
			return err
		}
		if err := writeFile(filepath.Join(themeOut, "__theme-switcher.js"), []byte(themeSwitcherJS)); err != nil {
			return err
		}

		if err := rewriteThemePaths(themeOut, "/__themes/"+name); err != nil {
			return fmt.Errorf("rewrite theme %q paths: %w", name, err)
		}
	}
	return nil
}

func writeThemeManifest(path string, themes []string, defaultName, current string) error {
	payload := map[string]interface{}{
		"themes":  themes,
		"default": defaultName,
		"current": current,
		"static":  true,
	}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, b)
}

// pathAttrRE matches href / src / action attributes pointing at root-anchored
// paths. The capture is greedy on attribute value contents so query strings
// and fragments come along for the rewrite.
var pathAttrRE = regexp.MustCompile(`(href|src|action)="(/[^"]*)"`)

// pathsThatStayAtRoot — internal endpoints and theme-independent media that
// the rewrite must NOT relocate so feeds, search, images, and the switcher
// always resolve from the document root regardless of theme subtree.
var pathsThatStayAtRoot = []string{
	"/atom.xml", "/sitemap.xml", "/robots.txt", "/_pagefind/",
	"/image/",
	"/__themes/",
	"/__themes.json",
	"/__theme-switcher.js",
}

func rewritePathsInHTML(content, prefix string) string {
	if prefix == "" {
		return content
	}
	return pathAttrRE.ReplaceAllStringFunc(content, func(m string) string {
		eq := strings.Index(m, `="`)
		if eq < 0 {
			return m
		}
		attr := m[:eq]
		url := m[eq+2 : len(m)-1]
		if strings.HasPrefix(url, "//") {
			return m
		}
		for _, keep := range pathsThatStayAtRoot {
			if url == strings.TrimSuffix(keep, "/") || url == keep || strings.HasPrefix(url, keep) {
				return m
			}
		}
		return attr + `="` + prefix + url + `"`
	})
}

func rewriteThemePaths(dir, prefix string) error {
	return filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		ext := strings.ToLower(filepath.Ext(p))
		if ext != ".html" && ext != ".xml" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out := rewritePathsInHTML(string(b), prefix)
		if out == string(b) {
			return nil
		}
		return os.WriteFile(p, []byte(out), 0o644)
	})
}

func exportIndex(outDir string) error {
	t, err := parseHTMLTemplate(config.C.Blog.Theme + "/index.html")
	if err != nil {
		return fmt.Errorf("parse index template: %w", err)
	}
	var buf bytes.Buffer
	view := newIndexView(withoutPrivate(blog.Blog.Groups()))
	if err := t.Execute(&buf, view); err != nil {
		return fmt.Errorf("exec index template: %w", err)
	}
	return writeFile(filepath.Join(outDir, "index.html"), buf.Bytes())
}

// exportPages renders every <source>/pages/*.md as /<basename>/index.html.
// Private pages are dropped (no auth enforcement on a static host).
func exportPages(outDir string) error {
	for _, p := range blog.Blog.Articles(blog.BlogTypes["page"]) {
		if p.IsPrivate() {
			continue
		}
		html, err := renderArticleHTML(p)
		if err != nil {
			return err
		}
		body, err := executePostTemplate(p, html)
		if err != nil {
			return err
		}
		if err := writeFile(urlToFile(outDir, p.URL), body); err != nil {
			return err
		}
	}
	return nil
}

func exportPosts(outDir string) error {
	groupTpl, indexFallback, err := loadGroupTemplate(config.C.Blog.Theme)
	if err != nil {
		return err
	}
	var walk func(articlepkg.Articles) error
	walk = func(list articlepkg.Articles) error {
		for _, a := range list {
			// Private articles can't enforce auth on a static host, so they
			// drop out of the export entirely. Their URL keeps resolving in
			// server mode (where the auth gate works).
			if a.IsPrivate() {
				continue
			}
			if len(a.SubArticle) == 0 {
				if err := exportLeaf(outDir, a); err != nil {
					return err
				}
				continue
			}
			// Group landing: feed the template a list with private subs
			// stripped so the rendered page never links to a 404. If the
			// filter empties the group entirely, skip rendering — the
			// parent already dropped the link via withoutPrivate.
			subs := withoutPrivate(a.SubArticle)
			if len(subs) == 0 {
				continue
			}
			var buf bytes.Buffer
			var view interface{}
			if indexFallback {
				view = newGroupAsIndexView(a, subs)
			} else {
				view = newGroupView(a, subs)
			}
			if err := groupTpl.Execute(&buf, view); err != nil {
				return err
			}
			if err := writeFile(urlToFile(outDir, a.URL), buf.Bytes()); err != nil {
				return err
			}
			if err := walk(a.SubArticle); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(blog.Blog.Groups())
}

// loadGroupTemplate prefers <theme>/group.html for sub-listings and falls
// back to <theme>/index.html so themes that haven't split out a group
// template keep rendering. The returned bool is true when the fallback
// path was taken — callers MUST pass an indexView in that case because
// index templates iterate fields that aren't on groupView (.Articles,
// .Feature, .Digest, .Rest, .Tag, .Group, ...).
func loadGroupTemplate(theme string) (*template.Template, bool, error) {
	groupPath := theme + "/group.html"
	if _, err := os.Stat(groupPath); err == nil {
		t, err := parseHTMLTemplate(groupPath)
		return t, false, err
	}
	t, err := parseHTMLTemplate(theme + "/index.html")
	return t, true, err
}

// withoutPrivate returns a shallow copy of list with private articles
// removed, recursing into groups so a group whose subs are all private
// drops out entirely. Used by export so the rendered tree never contains a
// link to a path that the export skipped.
func withoutPrivate(list articlepkg.Articles) articlepkg.Articles {
	out := make(articlepkg.Articles, 0, len(list))
	for _, a := range list {
		if a.IsPrivate() {
			continue
		}
		if len(a.SubArticle) > 0 {
			subs := withoutPrivate(a.SubArticle)
			if len(subs) == 0 {
				// Empty group after filtering — skip altogether so the
				// parent listing doesn't link to a 404.
				continue
			}
			// Groups carry their filtered children into home/navigation templates.
			// Avoid changing the shared in-memory tree used by HTTP mode.
			a = &articlepkg.Article{Meta: a.Meta, Source: a.Source, Content: a.Content, Parse: a.Parse, Tags: a.Tags, Summary: a.Summary, WordCount: a.WordCount, ReadingTimeMin: a.ReadingTimeMin, SubArticle: subs}
		}
		out = append(out, a)
	}
	return out
}

func exportLeaf(outDir string, a *articlepkg.Article) error {
	html, err := renderArticleHTML(a)
	if err != nil {
		return err
	}
	body, err := executePostTemplate(a, html)
	if err != nil {
		return err
	}
	return writeFile(urlToFile(outDir, a.URL), body)
}

func exportCollection(outDir, route, title string, list articlepkg.Articles) error {
	tpl, fallback, err := loadGroupTemplate(config.C.Blog.Theme)
	if err != nil {
		return err
	}
	group := &articlepkg.Article{Meta: articlepkg.Meta{Title: title, URL: route}}
	var view interface{}
	if fallback {
		view = newGroupAsIndexView(group, list)
	} else {
		view = newGroupView(group, list)
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, view); err != nil {
		return err
	}
	return writeFile(urlToFile(outDir, route), buf.Bytes())
}

func exportTags(outDir string) error {
	tags := blog.Blog.Tags()
	var entries articlepkg.Articles
	for _, tag := range tags {
		if len(withoutPrivate(blog.Blog.PostsByTag(tag))) > 0 {
			entries = append(entries, &articlepkg.Article{Meta: articlepkg.Meta{Title: "#" + tag, URL: "/tag/" + tag}})
		}
	}
	if err := exportCollection(outDir, "/tag", "Tags", entries); err != nil {
		return err
	}
	t, indexFallback, err := loadGroupTemplate(config.C.Blog.Theme)
	if err != nil {
		return err
	}
	for _, tag := range tags {
		filtered := withoutPrivate(blog.Blog.PostsByTag(tag))
		if len(filtered) == 0 {
			continue
		}
		synthetic := &articlepkg.Article{}
		synthetic.Title = "#" + tag
		synthetic.URL = "/tag/" + tag
		var buf bytes.Buffer
		var view interface{}
		if indexFallback {
			view = newGroupAsIndexView(synthetic, filtered)
		} else {
			view = newGroupView(synthetic, filtered)
		}
		if err := t.Execute(&buf, view); err != nil {
			return err
		}
		if err := writeFile(filepath.Join(outDir, "tag", tag, "index.html"), buf.Bytes()); err != nil {
			return err
		}
	}
	return nil
}

func exportFeeds(outDir string) error {
	feed := buildAtomFeed()
	var fbuf bytes.Buffer
	fbuf.WriteString(xml.Header)
	enc := xml.NewEncoder(&fbuf)
	enc.Indent("", "  ")
	if err := enc.Encode(feed); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(outDir, "atom.xml"), fbuf.Bytes()); err != nil {
		return err
	}

	sm := buildSitemap()
	var sbuf bytes.Buffer
	sbuf.WriteString(xml.Header)
	enc2 := xml.NewEncoder(&sbuf)
	enc2.Indent("", "  ")
	if err := enc2.Encode(sm); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(outDir, "sitemap.xml"), sbuf.Bytes()); err != nil {
		return err
	}

	domain := strings.TrimRight(config.C.Blog.Domain, "/")
	robots := fmt.Sprintf("User-agent: *\nAllow: /\nDisallow: /__themes/\n\nSitemap: %s/sitemap.xml\n", domain)
	return writeFile(filepath.Join(outDir, "robots.txt"), []byte(robots))
}

func exportNotFound(outDir string) error {
	rec := httptest.NewRecorder()
	notFound(rec, httptest.NewRequest("GET", "/__missing__", nil))
	return writeFile(filepath.Join(outDir, "404.html"), rec.Body.Bytes())
}

func executePostTemplate(a *articlepkg.Article, html string) ([]byte, error) {
	t, err := parseHTMLTemplate(config.C.Blog.Theme + "/post.html")
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	view := newArticleView(a, html, config.C.Blog.Domain)
	if err := t.Execute(&buf, view); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// urlToFile maps a route like /post/abc or /post/abc/def to outDir/post/abc/index.html.
func urlToFile(outDir, url string) string {
	clean := strings.TrimSuffix(strings.TrimPrefix(url, "/"), "/")
	if clean == "" {
		return filepath.Join(outDir, "index.html")
	}
	return filepath.Join(outDir, filepath.FromSlash(clean), "index.html")
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func copyAssets(outDir string) error {
	// Theme assets (CSS/JS): straight directory copy.
	for _, sub := range []string{"css", "js"} {
		src := filepath.Join(config.C.Blog.Theme, sub)
		if _, err := os.Stat(src); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		if err := copyTree(src, filepath.Join(outDir, sub)); err != nil {
			return fmt.Errorf("copy %s: %w", src, err)
		}
	}

	// Copy only attachments referenced by rendered public pages. Draft/private
	// images and stray non-Markdown notes must not become public static files.
	referenced := map[string]bool{}
	domain := strings.TrimRight(config.C.Blog.Domain, "/")
	metaTagRE := regexp.MustCompile(`(?i)<meta\b[^>]*>`)
	metaContentRE := regexp.MustCompile(`(?i)\bcontent="([^"]+)"`)
	metaImgPropRE := regexp.MustCompile(`(?i)\b(?:property|name)="(?:og:image|twitter:image)"`)
	recordImageRef := func(raw string) {
		val := stdhtml.UnescapeString(raw)
		if domain != "" && strings.HasPrefix(val, domain+"/") {
			val = strings.TrimPrefix(val, domain)
		}
		u, err := url.Parse(val)
		if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(u.Path, "/image/") {
			return
		}
		rel := strings.TrimPrefix(u.Path, "/image/")
		safe := rel != "" && pathpkg.Clean(rel) == rel && !strings.HasPrefix(rel, "/") && !strings.Contains(rel, "\\")
		for _, part := range strings.Split(rel, "/") {
			if strings.HasPrefix(part, ".") {
				safe = false
			}
		}
		if safe {
			referenced[rel] = true
		}
	}
	if err := filepath.Walk(outDir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || filepath.Ext(p) != ".html" {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		htmlStr := string(data)
		for _, m := range assetAttrRE.FindAllStringSubmatch(htmlStr, -1) {
			recordImageRef(m[2])
		}
		for _, tag := range metaTagRE.FindAllString(htmlStr, -1) {
			if metaImgPropRE.MatchString(tag) {
				if cm := metaContentRE.FindStringSubmatch(tag); len(cm) > 1 {
					recordImageRef(cm[1])
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	source, err := filepath.EvalSymlinks(config.C.Blog.Source)
	if err != nil {
		return err
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return err
	}
	for rel := range referenced {
		for _, prefix := range []string{"resource/image", "image", ""} {
			candidate := filepath.Join(source, prefix, filepath.FromSlash(rel))
			real, err := filepath.EvalSymlinks(candidate)
			if err != nil {
				continue
			}
			if !strings.HasPrefix(real, source+string(filepath.Separator)) {
				continue
			}
			fi, err := os.Stat(real)
			if err != nil || !fi.Mode().IsRegular() || strings.EqualFold(filepath.Ext(real), ".md") {
				continue
			}
			hidden, err := blog.FolderHidden(filepath.Dir(real))
			if err != nil {
				return err
			}
			if hidden && !config.C.Blog.IncludeHidden {
				continue
			}
			if err := copyFile(real, filepath.Join(outDir, "image", filepath.FromSlash(rel))); err != nil {
				return err
			}
			break
		}
	}
	return nil
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if p != src && strings.HasPrefix(info.Name(), ".") {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(p, target)
	})
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func writeCNAME(outDir string) error {
	cname := strings.TrimSpace(config.C.Blog.CNAME)
	if cname == "" {
		return nil
	}
	return writeFile(filepath.Join(outDir, "CNAME"), []byte(cname+"\n"))
}

// keep pathpkg used; small helper to validate URLs from the article model.
var _ = pathpkg.Join
