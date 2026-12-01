package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sbraveyoung/gobog/src/blog"
	"github.com/sbraveyoung/gobog/src/config"
)

func TestSearchHandlerEscapesQueryXSS(t *testing.T) {
	root := t.TempDir()
	prev := config.C.Blog
	config.C.Blog.Source = root
	config.C.Blog.Theme = filepath.Join(repoRoot(t), "themes", "minimal")
	config.C.Blog.Domain = "https://example.com"
	t.Cleanup(func() { config.C.Blog = prev })

	os.MkdirAll(filepath.Join(root, "post"), 0755)
	os.WriteFile(filepath.Join(root, "post/a.md"), []byte("---\ntitle: Safe Note\nurl: /post/safe\nid: safe\ncreate_time: 2026-10-12 12:00:00\n---\nhello world\n"), 0644)
	if err := blog.Blog.Reload(); err != nil {
		t.Fatal(err)
	}

	xss := `<script>alert(1)</script>`
	req := httptest.NewRequest("GET", "/search?query=%3Cscript%3Ealert(1)%3C/script%3E", nil)
	w := httptest.NewRecorder()
	searchHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("search status = %d", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, xss) {
		t.Fatalf("unescaped query script tag leaked in response:\n%s", body)
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("expected escaped search query in title, got:\n%s", body)
	}
}

func TestTrailingSlashRoutesServeMode(t *testing.T) {
	root := t.TempDir()
	prev := config.C.Blog
	config.C.Blog.Source = root
	config.C.Blog.Theme = filepath.Join(repoRoot(t), "themes", "minimal")
	config.C.Blog.Domain = "https://example.com"
	t.Cleanup(func() { config.C.Blog = prev })

	os.MkdirAll(filepath.Join(root, "post"), 0755)
	os.MkdirAll(filepath.Join(root, "pages"), 0755)
	os.WriteFile(filepath.Join(root, "post/a.md"), []byte("---\ntitle: Post A\nurl: /post/a\nid: a\ncreate_time: 2026-10-12 12:00:00\n---\npost body\n"), 0644)
	os.WriteFile(filepath.Join(root, "pages/about.md"), []byte("---\ntitle: About\nurl: /about\nid: about\ncreate_time: 2026-10-12 12:00:00\n---\nabout body\n"), 0644)
	if err := blog.Blog.Reload(); err != nil {
		t.Fatal(err)
	}

	h := server.newHandler()
	for _, route := range []string{"/post/a", "/post/a/", "/about", "/about/"} {
		req := httptest.NewRequest("GET", route, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", route, w.Code)
		}
	}
}

func TestAllSixThemesExportAndEscapeSafely(t *testing.T) {
	themes := []string{"minimal", "sepia", "ocean", "letter", "press", "tufte"}
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "post"), 0755)
	os.WriteFile(filepath.Join(root, "post/hello.md"), []byte("---\ntitle: Title \"Quoted\"\ndescription: Desc \"Quoted\"\nurl: /post/hello\nid: hello\ncreate_time: 2026-10-12 12:00:00\ntags: [go]\n---\n## Heading One\n\nBody paragraph.\n\n## Heading Two\n\nSecond section.\n\n## Heading Three\n\nThird section.\n"), 0644)

	prevBlog := config.C.Blog
	prevComments := config.C.Comments
	t.Cleanup(func() {
		config.C.Blog = prevBlog
		config.C.Comments = prevComments
	})

	config.C.Blog.Source = root
	config.C.Blog.Domain = "https://example.com"
	config.C.Blog.Title = "Site"
	config.C.Blog.Author = "Author"
	config.C.Comments = config.CommentsConfig{
		Enabled:    true,
		Provider:   "giscus",
		Repo:       "owner/repo",
		RepoID:     "R_1",
		Category:   "General",
		CategoryID: "DIC_1",
	}
	if err := blog.Blog.Reload(); err != nil {
		t.Fatal(err)
	}

	for _, name := range themes {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			config.C.Blog.Theme = filepath.Join(repoRoot(t), "themes", name)
			if err := Export(out); err != nil {
				t.Fatalf("Export(%s): %v", name, err)
			}

			idxBytes, err := os.ReadFile(filepath.Join(out, "index.html"))
			if err != nil {
				t.Fatal(err)
			}
			idx := string(idxBytes)
			for _, want := range []string{"/_pagefind/pagefind-ui.js", `id="site-search"`} {
				if !strings.Contains(idx, want) {
					t.Errorf("%s index.html missing %s", name, want)
				}
			}

			postBytes, err := os.ReadFile(filepath.Join(out, "post/hello/index.html"))
			if err != nil {
				t.Fatal(err)
			}
			post := string(postBytes)
			escapedTitle := "Title &#34;Quoted&#34;"
			if count := strings.Count(post, fmt.Sprintf(">%s</h1>", escapedTitle)); count != 1 {
				t.Errorf("%s post.html <h1> escaped title count = %d, want 1", name, count)
			}
			if strings.Contains(post, `<h2>Title`) {
				t.Errorf("%s post.html rendered duplicate <h2> title", name)
			}
			if strings.Contains(post, `content="Title "Quoted""`) || strings.Contains(post, `content="Desc "Quoted""`) {
				t.Errorf("%s post.html left unescaped quotes in meta attribute", name)
			}
			for _, want := range []string{
				"data-pagefind-body",
				"https://giscus.app/client.js",
				"/js/site.js",
				"post-toc-list",
				`rel="icon" href="/css/favicon.svg"`,
			} {
				if !strings.Contains(post, want) {
					t.Errorf("%s post.html missing %s", name, want)
				}
			}
		})
	}
}
