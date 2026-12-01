package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/sbraveyoung/gobog/src/article"
	"github.com/sbraveyoung/gobog/src/blog"
	"github.com/sbraveyoung/gobog/src/config"
)

func TestBuildAtomFeedCapsAndSortsNewestFirst(t *testing.T) {
	prev := config.C.Blog
	config.C.Blog.Domain = "https://example.com"
	config.C.Blog.Title = "Blog"
	config.C.Blog.Author = "Tester"
	config.C.Blog.Timezone = ""
	config.C.Blog.FeedLimit = 0
	t.Cleanup(func() { config.C.Blog = prev })

	var posts article.Articles
	for i := 1; i <= 60; i++ {
		day := (i-1)%28 + 1
		month := 1 + (i-1)/28
		stamp := fmt.Sprintf("2026-%02d-%02d 12:00:00", month, day)
		posts = append(posts, &article.Article{
			Meta: article.Meta{
				Title:       fmt.Sprintf("Post %02d", i),
				URL:         fmt.Sprintf("/post/%02d", i),
				CreateTime:  stamp,
				UpdatedTime: stamp,
			},
		})
	}
	blog.Blog.SetForTesting(map[string]article.Articles{
		blog.BlogTypes["post"]: posts,
	})

	feed := buildAtomFeed()
	if len(feed.Entries) != defaultFeedLimit {
		t.Fatalf("got %d entries, want %d", len(feed.Entries), defaultFeedLimit)
	}
	if feed.Entries[0].Title != "Post 60" {
		t.Errorf("first entry = %q, want Post 60 (newest)", feed.Entries[0].Title)
	}
	if feed.Entries[len(feed.Entries)-1].Title != "Post 11" {
		t.Errorf("last entry = %q, want Post 11", feed.Entries[len(feed.Entries)-1].Title)
	}

	config.C.Blog.FeedLimit = 5
	limited := buildAtomFeed()
	if len(limited.Entries) != 5 {
		t.Fatalf("custom FeedLimit=5 got %d entries", len(limited.Entries))
	}
}

func TestBuildAtomFeedRespectsTimezone(t *testing.T) {
	prev := config.C.Blog
	config.C.Blog.Domain = "https://example.com"
	config.C.Blog.Timezone = "Asia/Shanghai"
	t.Cleanup(func() { config.C.Blog = prev })

	p := &article.Article{
		Meta: article.Meta{
			Title:       "Local Time",
			URL:         "/post/tz",
			CreateTime:  "2026-10-12 09:00:00",
			UpdatedTime: "2026-10-12 10:30:00",
		},
	}
	blog.Blog.SetForTesting(map[string]article.Articles{
		blog.BlogTypes["post"]: {p},
	})

	feed := buildAtomFeed()
	if len(feed.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(feed.Entries))
	}
	if feed.Entries[0].Published != "2026-10-12T09:00:00+08:00" {
		t.Errorf("published = %q, want 2026-10-12T09:00:00+08:00", feed.Entries[0].Published)
	}
	if feed.Entries[0].Updated != "2026-10-12T10:30:00+08:00" {
		t.Errorf("updated = %q, want 2026-10-12T10:30:00+08:00", feed.Entries[0].Updated)
	}
}

func TestBuildSitemapEscapesTags(t *testing.T) {
	prev := config.C.Blog
	config.C.Blog.Domain = "https://example.com"
	t.Cleanup(func() { config.C.Blog = prev })

	p := &article.Article{
		Meta: article.Meta{Title: "Tagged", URL: "/post/tagged", CreateTime: "2026-10-12 09:00:00"},
		Tags: []string{"Go 语言", "C++"},
	}
	blog.Blog.SetForTesting(map[string]article.Articles{
		blog.BlogTypes["post"]: {p},
	})

	sm := buildSitemap()
	var locs []string
	for _, u := range sm.URLs {
		locs = append(locs, u.Loc)
	}
	joined := strings.Join(locs, "\n")
	if !strings.Contains(joined, "https://example.com/tag/Go%20%E8%AF%AD%E8%A8%80") {
		t.Errorf("tag URL not escaped in sitemap: %s", joined)
	}
}
