package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	articlepkg "github.com/sbraveyoung/gobog/src/article"
	"github.com/sbraveyoung/gobog/src/blog"
	"github.com/sbraveyoung/gobog/src/config"
)

type Server struct{}

var server = &Server{}

type bingResp struct {
	Images []struct {
		Url string `json:"url"`
	} `json:"images"`
}

// Run is the entrypoint for the HTTP servers. It blocks until an interrupt
// or termination signal triggers graceful shutdown. Used by main.go when not
// running in static-export mode.
func Run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	backupStop := make(chan struct{})
	defer close(backupStop)
	startBackupWorker(backupStop)

	// Try to load the TLS keypair upfront. Missing or unreadable files
	// downgrade to a warning so the operator can still run plain HTTP for
	// dev/local setups without scrubbing [http].cert/key from the config.
	var tlsCert *tls.Certificate
	if config.C.Http.Cert != "" && config.C.Http.Key != "" {
		c, err := tls.LoadX509KeyPair(config.C.Http.Cert, config.C.Http.Key)
		if err != nil {
			slog.Warn("TLS keypair could not be loaded, continuing without HTTPS", "err", err)
		} else {
			tlsCert = &c
		}
	}

	servers := []*http.Server{}

	// Plain HTTP: only act as a redirector when TLS actually loaded;
	// otherwise serve the site directly so [http].redirect_tls=true with
	// a missing cert doesn't bounce users into a void.
	if config.C.Http.Addr != "" {
		var handler http.Handler
		if config.C.Http.RedirectTLS && tlsCert != nil && config.C.Http.Addrs != "" {
			handler = http.HandlerFunc(redirectToHTTPS)
		} else {
			handler = server.newHandler()
		}
		servers = append(servers, &http.Server{
			Addr:              config.C.Http.Addr,
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		})
	}

	if config.C.Http.Addrs != "" && tlsCert != nil {
		servers = append(servers, &http.Server{
			Addr:              config.C.Http.Addrs,
			Handler:           server.newHandler(),
			ReadHeaderTimeout: 10 * time.Second,
			TLSConfig: &tls.Config{
				Certificates: []tls.Certificate{*tlsCert},
			},
		})
	}

	if len(servers) == 0 {
		return fmt.Errorf("no listeners configured: set [http].addr and/or [http].addrs")
	}

	errCh := make(chan error, len(servers))
	for _, srv := range servers {
		srv := srv
		go func() {
			var err error
			if srv.TLSConfig != nil {
				err = srv.ListenAndServeTLS("", "")
			} else {
				err = srv.ListenAndServe()
			}
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}()
	}

	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-errCh:
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, srv := range servers {
		if err := srv.Shutdown(shutCtx); err != nil {
			slog.Warn("http shutdown", "addr", srv.Addr, "err", err)
		}
	}
	return serveErr
}

func redirectToHTTPS(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	addrs := strings.TrimPrefix(config.C.Http.Addrs, ":")
	target := "https://" + host
	if addrs != "" && addrs != "443" {
		target += ":" + addrs
	}
	target += r.URL.RequestURI()
	http.Redirect(w, r, target, http.StatusMovedPermanently)
}

func (s *Server) newHandler() http.Handler {
	mux := http.NewServeMux()
	// Catch-all "/" handles the home page AND any /<page-slug> registered
	// under <source>/pages/. Specific routes below take precedence.
	mux.HandleFunc("/", logMiddle(rootHandler))
	mux.HandleFunc("/post/", logMiddle(postHandler))
	mux.HandleFunc("/tag/", logMiddle(tagHandler))
	mux.HandleFunc("/archive", logMiddle(archiveHandler))
	mux.HandleFunc("/archive/", logMiddle(archiveHandler))
	mux.HandleFunc("/search", logMiddle(searchHandler))
	mux.HandleFunc("/atom.xml", logMiddle(atomHandler))
	mux.HandleFunc("/sitemap.xml", logMiddle(sitemapHandler))
	mux.HandleFunc("/robots.txt", logMiddle(robotsHandler))
	mux.HandleFunc("/healthz", healthzHandler)
	mux.HandleFunc("/image/", logMiddle(imageHandler))
	mux.HandleFunc("/css/", logMiddle(cssHandler))
	mux.HandleFunc("/js/", logMiddle(jsHandler))
	mux.HandleFunc("/bing_img", logMiddle(bingImgHandler))
	mux.HandleFunc("/snippet", logMiddle(snippetHandler))
	mux.HandleFunc("/snippet/", logMiddle(snippetHandler))
	mux.HandleFunc("/__themes.json", logMiddle(themesJSONHandler))
	mux.HandleFunc("/__theme-switcher.js", themeSwitcherJSHandler)
	return mux
}

func logMiddle(f func(w http.ResponseWriter, r *http.Request)) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		slog.Info("http request", "method", r.Method, "url", r.URL.String())
		f(w, r)
	}
}

func normalizeRoutePath(p string) string {
	if p == "/" {
		return "/"
	}
	return strings.TrimSuffix(p, "/")
}

func rootHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/" {
		t, err := parseHTMLTemplate(themeFor(r) + "/index.html")
		if err != nil {
			slog.Error("parse index template", "err", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		view := newIndexView(blog.Blog.Groups())
		if err := t.Execute(w, view); err != nil {
			slog.Error("exec index template", "err", err)
		}
		return
	}
	// Top-level pages (e.g. pages/about.md → /about). These are matched
	// last so reserved routes like /post/, /tag/, /atom.xml win first.
	reqPath := normalizeRoutePath(r.URL.Path)
	pages := blog.Blog.Articles(blog.BlogTypes["page"])
	for _, p := range pages {
		if normalizeRoutePath(p.URL) == reqPath {
			renderPost(w, r, p)
			return
		}
	}
	notFound(w, r)
}

func postHandler(w http.ResponseWriter, r *http.Request) {
	urlPath := normalizeRoutePath(r.URL.Path)
	matched := findArticle(blog.Blog.Groups(), urlPath)
	if matched == nil {
		// Diagnostic: dump up to 5 known URLs so an operator hitting an
		// unexpected 404 can see what the scanner actually has indexed.
		known := knownPostURLs(5)
		slog.Warn("post 404", "requested", urlPath, "indexed", len(blog.Blog.AllPosts()), "sample", known)
		notFound(w, r)
		return
	}
	if len(matched.SubArticle) == 0 {
		renderPost(w, r, matched)
	} else {
		renderGroup(w, r, matched, matched.SubArticle)
	}
}

// knownPostURLs returns up to n leaf-post URLs from the index — used to
// surface diagnostics on /post/ 404s.
func knownPostURLs(n int) []string {
	all := blog.Blog.AllPosts()
	if len(all) > n {
		all = all[:n]
	}
	out := make([]string, 0, len(all))
	for _, a := range all {
		out = append(out, a.URL)
	}
	return out
}

// findArticle walks the article tree (any depth) looking for an exact URL
// match. The earlier version short-circuited recursion unless the requested
// path started with the group's URL — but that breaks when an article's
// front-matter pins a URL that doesn't share its parent group's slug
// (typical with legacy posts whose `url:` was rewritten to `/post/<hex>/<hex>`
// but whose physical location is now nested deeper). Walk every node.
func findArticle(list articlepkg.Articles, urlPath string) *articlepkg.Article {
	target := normalizeRoutePath(urlPath)
	for _, a := range list {
		if normalizeRoutePath(a.URL) == target {
			return a
		}
		if len(a.SubArticle) > 0 {
			if hit := findArticle(a.SubArticle, target); hit != nil {
				return hit
			}
		}
	}
	return nil
}

func renderPost(w http.ResponseWriter, r *http.Request, article *articlepkg.Article) {
	// Private articles gate the body behind HTTP Basic auth, but only if
	// auth is configured. Without [auth], private notes are inaccessible
	// (503) rather than silently public.
	if article.IsPrivate() && !requireAuth(w, r) {
		return
	}

	parse, err := renderArticleHTML(article)
	if err != nil {
		slog.Warn("render markdown", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	t, err := parseHTMLTemplate(themeFor(r) + "/post.html")
	if err != nil {
		slog.Warn("parse post template", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	view := newArticleView(article, parse, config.C.Blog.Domain)
	if err := t.Execute(w, view); err != nil {
		slog.Warn("exec post template", "err", err)
	}
}

// renderGroup uses the theme's group.html when present, falling back to
// index.html so older themes (and themes still tracking the original gobog
// layout) keep working. Group pages get a richer view: title (group name),
// breadcrumb, sub-articles list — index.html only ever sees the top-level
// groups, so reusing it for a sub-group landing was always a half-fit.
//
// When the fallback to index.html kicks in (letter / press / tufte don't
// ship a group.html), we pass an indexView built from the group's contents
// instead of a groupView, because the index templates iterate fields that
// don't exist on groupView (.Articles, .Feature, .Digest, .Rest, .Tag,
// .Group, ...). See loadGroupTemplate + newGroupAsIndexView.
func renderGroup(w http.ResponseWriter, r *http.Request, group *articlepkg.Article, list articlepkg.Articles) {
	tpl, indexFallback, err := loadGroupTemplate(themeFor(r))
	if err != nil {
		slog.Warn("parse group template", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	var view interface{}
	if indexFallback {
		view = newGroupAsIndexView(group, list)
	} else {
		view = newGroupView(group, list)
	}
	if err := tpl.Execute(w, view); err != nil {
		slog.Warn("exec group template", "err", err)
	}
}

func tagHandler(w http.ResponseWriter, r *http.Request) {
	tag := strings.TrimPrefix(r.URL.Path, "/tag/")
	tag = strings.Trim(tag, "/")
	if tag == "" {
		// All-tags index page: render the post template using a synthetic
		// article whose body lists every tag.
		var sb strings.Builder
		sb.WriteString("<ul>")
		for _, t := range blog.Blog.Tags() {
			escaped := template.HTMLEscapeString(t)
			fmt.Fprintf(&sb, "<li><a href=\"/tag/%s\">%s</a></li>", escaped, escaped)
		}
		sb.WriteString("</ul>")
		writeSyntheticPost(w, r, "Tags", sb.String())
		return
	}
	posts := blog.Blog.PostsByTag(tag)
	if len(posts) == 0 {
		notFound(w, r)
		return
	}
	synthetic := &articlepkg.Article{}
	synthetic.Title = "#" + tag
	synthetic.URL = "/tag/" + tag
	renderGroup(w, r, synthetic, posts)
}

func archiveHandler(w http.ResponseWriter, r *http.Request) {
	synthetic := &articlepkg.Article{}
	synthetic.Title = "Archive"
	synthetic.URL = "/archive"
	renderGroup(w, r, synthetic, withoutPrivate(blog.Blog.AllPosts()))
}

func searchHandler(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("query"))
	if q == "" {
		writeSyntheticPost(w, r, "Search", `<form method="get" action="/search"><input name="query" placeholder="search" autofocus/><button>Go</button></form>`)
		return
	}
	results := searchPosts(q)
	if len(results) == 0 {
		writeSyntheticPost(w, r, "Search: "+q, "<p>No matching posts.</p>")
		return
	}
	synthetic := &articlepkg.Article{}
	synthetic.Title = "Search: " + q
	synthetic.URL = "/search?query=" + q
	renderGroup(w, r, synthetic, results)
}

func searchPosts(query string) articlepkg.Articles {
	q := strings.ToLower(query)
	type scored struct {
		a     *articlepkg.Article
		score int
	}
	var hits []scored
	for _, a := range blog.Blog.AllPosts() {
		if a.IsPrivate() {
			continue
		}
		score := 0
		title := strings.ToLower(a.Title)
		if strings.Contains(title, q) {
			score += 10
		}
		for _, t := range a.Tags {
			if strings.Contains(strings.ToLower(t), q) {
				score += 5
			}
		}
		if strings.Contains(strings.ToLower(string(a.Content)), q) {
			score += 1
		}
		if score > 0 {
			hits = append(hits, scored{a, score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	out := make(articlepkg.Articles, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.a)
	}
	return out
}

func writeSyntheticPost(w http.ResponseWriter, r *http.Request, title, bodyHTML string) {
	t, err := parseHTMLTemplate(themeFor(r) + "/post.html")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	a := &articlepkg.Article{}
	a.Title = title
	a.URL = "/"
	view := newArticleView(a, bodyHTML, config.C.Blog.Domain)
	_ = t.Execute(w, view)
}

func notFound(w http.ResponseWriter, r *http.Request) {
	slog.Warn("404", "path", r.URL.Path)
	t, err := parseHTMLTemplate(themeFor(r) + "/post.html")
	if err == nil {
		w.WriteHeader(http.StatusNotFound)
		a := &articlepkg.Article{}
		a.Title = "404 Not Found"
		view := newArticleView(a, "<p>Path "+template.HTMLEscapeString(r.URL.Path)+" does not exist.</p><p><a href=\"/\">Home</a></p>", config.C.Blog.Domain)
		view.Canonical = ""
		view.IsNotFound = true
		_ = t.Execute(w, view)
		return
	}
	http.NotFound(w, r)
}

func healthzHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	w.Write([]byte("ok"))
}

// safeServeFile serves <root>/<r.URL.Path> after verifying that the cleaned
// URL still starts with the given prefix and that the resulting filesystem
// path stays within root. Defends against /image/../../etc/passwd-style
// traversal: even though path.Clean would happily fold the .. to /etc/passwd
// (still under root in absolute terms if root is shallow), we additionally
// require the cleaned URL path to retain its /image/ scope.
func safeServeFile(w http.ResponseWriter, r *http.Request, root, prefix string) {
	cleaned := path.Clean("/" + r.URL.Path)
	if cleaned != strings.TrimRight(prefix, "/") && !strings.HasPrefix(cleaned, prefix) {
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(root, filepath.FromSlash(cleaned))
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	fullAbs, err := filepath.Abs(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !strings.HasPrefix(fullAbs, rootAbs+string(filepath.Separator)) && fullAbs != rootAbs {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, full)
}

func imageHandler(w http.ResponseWriter, r *http.Request) {
	// Resolution order for /image/<rest>:
	//   1. <source>/resource/image/<rest> — canonical new layout.
	//   2. <source>/image/<rest>          — legacy gobog layout.
	//   3. Wiki index lookup by basename  — Obsidian-style attachments
	//                                       scattered through the vault.
	cleaned := path.Clean("/" + r.URL.Path)
	if !strings.HasPrefix(cleaned, "/image/") {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(cleaned, "/image/")

	realRoot, rootErr := filepath.EvalSymlinks(config.C.Blog.Source)
	if rootErr != nil {
		http.NotFound(w, r)
		return
	}
	realRoot, rootErr = filepath.Abs(realRoot)
	if rootErr != nil {
		http.NotFound(w, r)
		return
	}

	hasHiddenSegment := func(abs string) bool {
		rel, err := filepath.Rel(realRoot, abs)
		if err != nil {
			return true
		}
		for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
			if strings.HasPrefix(part, ".") {
				return true
			}
		}
		for dir := filepath.Dir(abs); ; dir = filepath.Dir(dir) {
			if hidden, err := blog.FolderHidden(dir); err != nil || (hidden && !config.C.Blog.IncludeHidden) {
				return true
			}
			if dir == realRoot || dir == filepath.Dir(dir) {
				break
			}
		}
		return false
	}

	tryPath := func(rel string) string {
		full := filepath.Join(realRoot, filepath.FromSlash(rel))
		real, err := filepath.EvalSymlinks(full)
		if err != nil || !strings.HasPrefix(real, realRoot+string(filepath.Separator)) {
			return ""
		}
		if strings.EqualFold(filepath.Ext(real), ".md") || hasHiddenSegment(real) {
			return ""
		}
		if fi, err := os.Stat(real); err == nil && fi.Mode().IsRegular() {
			return real
		}
		return ""
	}

	var fullAbs string
	if fullAbs = tryPath(filepath.Join("resource", "image", rest)); fullAbs == "" {
		fullAbs = tryPath(filepath.Join("image", rest))
	}
	if fullAbs == "" {
		base := path.Base(cleaned)
		if rel := blog.Blog.Wiki().ResolveImage(base); rel != "" {
			fullAbs = tryPath(rel)
		}
	}
	if fullAbs == "" {
		http.NotFound(w, r)
		return
	}

	// Watermark JPEG/PNG when configured. serveWatermarked falls back
	// internally if the format isn't supported or decoding fails.
	if serveWatermarked(w, r, fullAbs) {
		return
	}
	http.ServeFile(w, r, fullAbs)
}

func cssHandler(w http.ResponseWriter, r *http.Request) {
	safeServeFile(w, r, themeFor(r), "/css/")
}

func jsHandler(w http.ResponseWriter, r *http.Request) {
	safeServeFile(w, r, themeFor(r), "/js/")
}

func bingImgHandler(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if err := recover(); err != nil {
			slog.Error("panic in bingImgHandler", "err", err)
		}
	}()
	const apiURL = "https://cn.bing.com/HPImageArchive.aspx?format=js&idx=0&n=1"

	client := &http.Client{Timeout: 10 * time.Second}

	apiResp, err := client.Get(apiURL)
	if err != nil {
		slog.Error("bing api", "err", err)
		http.Error(w, "Server Error", http.StatusBadGateway)
		return
	}
	defer apiResp.Body.Close()
	if apiResp.StatusCode != http.StatusOK {
		slog.Error("bing api status", "status", apiResp.Status)
		http.Error(w, "Server Error", http.StatusBadGateway)
		return
	}

	var j bingResp
	if err := json.NewDecoder(apiResp.Body).Decode(&j); err != nil {
		slog.Error("bing decode", "err", err)
		http.Error(w, "Server Error", http.StatusBadGateway)
		return
	}
	if len(j.Images) == 0 {
		http.Error(w, "Server Error", http.StatusBadGateway)
		return
	}

	imgResp, err := client.Get("https://cn.bing.com" + j.Images[0].Url)
	if err != nil {
		slog.Error("bing fetch", "err", err)
		http.Error(w, "Server Error", http.StatusBadGateway)
		return
	}
	defer imgResp.Body.Close()
	if imgResp.StatusCode != http.StatusOK {
		http.Error(w, "Server Error", http.StatusBadGateway)
		return
	}
	if ct := imgResp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	_, _ = io.Copy(w, imgResp.Body)
}
