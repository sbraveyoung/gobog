package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sbraveyoung/gobog/src/blog"
	"github.com/sbraveyoung/gobog/src/config"
)

func TestNewProjectMetasValidation(t *testing.T) {
	prev := config.C.Blog.Projects
	t.Cleanup(func() { config.C.Blog.Projects = prev })

	config.C.Blog.Projects = []config.ProjectLink{
		{Name: "  轻舟 · Qingzhou ", URL: " https://qingzhou-app.github.io/qingzhou/ ", Description: " 原生客户端 ", Tag: " iOS · macOS "},
		{Name: "HTTP Project", URL: "http://example.com/demo"},
		{Name: "Internal Page", URL: "/projects/demo"},
		{Name: "Missing URL", URL: "   "},
		{Name: "   ", URL: "https://example.com/no-name"},
		{Name: "XSS Scheme", URL: "javascript:alert(1)"},
		{Name: "Data Scheme", URL: "data:text/html,<h1>x</h1>"},
		{Name: "Protocol Relative", URL: "//evil.example/phish"},
		{Name: "Bare Path", URL: "relative/no-slash"},
	}

	got := newProjectMetas()
	if len(got) != 3 {
		t.Fatalf("newProjectMetas len = %d, want 3: %+v", len(got), got)
	}

	if got[0].Name != "轻舟 · Qingzhou" || got[0].URL != "https://qingzhou-app.github.io/qingzhou/" ||
		got[0].Description != "原生客户端" || got[0].Tag != "iOS · macOS" || !got[0].External {
		t.Errorf("got[0] = %+v, unexpected fields", got[0])
	}
	if !got[1].External || got[1].URL != "http://example.com/demo" {
		t.Errorf("got[1] = %+v, want external http URL", got[1])
	}
	if got[2].External || got[2].URL != "/projects/demo" {
		t.Errorf("got[2] = %+v, want internal /projects/demo", got[2])
	}
}

func TestExportProjectsAllThemes(t *testing.T) {
	source, out := t.TempDir(), t.TempDir()
	previousBlog, previousExport := blog.Blog, config.ExportDir
	previousConfig := config.C.Blog
	blog.Blog = &blog.BlogST{}
	config.C.Blog = config.BlogConfig{
		Source: source,
		Theme:  "../../themes/minimal",
		Domain: "https://sbrave.cn",
		Title:  "Test Blog",
		Author: "tester",
		Projects: []config.ProjectLink{
			{
				Name:        "轻舟 · Qingzhou",
				URL:         "https://qingzhou-app.github.io/qingzhou/",
				Description: "原生 iOS / macOS VPN 客户端，基于 SwiftUI 与 xray-core。",
				Tag:         "iOS · macOS",
			},
			{
				Name:        "OpenStage",
				URL:         "https://sbrave.cn/openstage/",
				Description: "原生 macOS 多显示器工作台与 TabStack 平铺窗口管理器。",
				Tag:         "macOS",
			},
		},
	}
	config.ExportDir = out
	t.Cleanup(func() {
		blog.Blog, config.ExportDir = previousBlog, previousExport
		config.C.Blog = previousConfig
	})

	postPath := filepath.Join(source, "post", "hello.md")
	if err := os.MkdirAll(filepath.Dir(postPath), 0o755); err != nil {
		t.Fatal(err)
	}
	postBody := "---\ntitle: Hello\nurl: /post/hello\ntags: [go]\ncreate_time: 2026-01-01 00:00:00\n---\nHello world.\n"
	if err := os.WriteFile(postPath, []byte(postBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := blog.Blog.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := Export(out); err != nil {
		t.Fatal(err)
	}

	homePages := []string{
		"index.html",
		"__themes/sepia/index.html",
		"__themes/ocean/index.html",
		"__themes/letter/index.html",
		"__themes/press/index.html",
		"__themes/tufte/index.html",
	}
	for _, rel := range homePages {
		data, err := os.ReadFile(filepath.Join(out, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		html := string(data)
		for _, want := range []string{
			"home-projects",
			`href="https://qingzhou-app.github.io/qingzhou/"`,
			`href="https://sbrave.cn/openstage/"`,
			`target="_blank" rel="noopener noreferrer"`,
			"轻舟 · Qingzhou",
			"OpenStage",
			"iOS · macOS",
			"data-pagefind-ignore",
		} {
			if !strings.Contains(html, want) {
				t.Errorf("%s missing %q", rel, want)
			}
		}
	}

	// Tag and archive views must not render the homepage projects section.
	nonHomePages := []string{
		"tag/go/index.html",
		"archive/index.html",
		"__themes/letter/tag/go/index.html",
		"__themes/letter/archive/index.html",
		"__themes/press/tag/go/index.html",
		"__themes/press/archive/index.html",
		"__themes/tufte/tag/go/index.html",
		"__themes/tufte/archive/index.html",
	}
	for _, rel := range nonHomePages {
		data, err := os.ReadFile(filepath.Join(out, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if strings.Contains(string(data), "home-projects") {
			t.Errorf("%s unexpectedly rendered home-projects", rel)
		}
	}
}

func TestExportProjectsEmptyOmitted(t *testing.T) {
	source, out := t.TempDir(), t.TempDir()
	previousBlog, previousExport := blog.Blog, config.ExportDir
	previousConfig := config.C.Blog
	blog.Blog = &blog.BlogST{}
	config.C.Blog = config.BlogConfig{
		Source: source,
		Theme:  "../../themes/minimal",
		Domain: "https://sbrave.cn",
		Title:  "Test Blog",
		Author: "tester",
	}
	config.ExportDir = out
	t.Cleanup(func() {
		blog.Blog, config.ExportDir = previousBlog, previousExport
		config.C.Blog = previousConfig
	})

	postPath := filepath.Join(source, "post", "hello.md")
	if err := os.MkdirAll(filepath.Dir(postPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(postPath, []byte("---\ntitle: Hello\nurl: /post/hello\n---\nBody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := blog.Blog.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := Export(out); err != nil {
		t.Fatal(err)
	}

	for _, rel := range []string{
		"index.html",
		"__themes/sepia/index.html",
		"__themes/ocean/index.html",
		"__themes/letter/index.html",
		"__themes/press/index.html",
		"__themes/tufte/index.html",
	} {
		data, err := os.ReadFile(filepath.Join(out, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if strings.Contains(string(data), "home-projects") {
			t.Errorf("%s rendered home-projects when Projects config is empty", rel)
		}
	}
}
