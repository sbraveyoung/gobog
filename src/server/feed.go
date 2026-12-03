package server

import (
	"encoding/xml"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	articlepkg "github.com/sbraveyoung/gobog/src/article"
	"github.com/sbraveyoung/gobog/src/blog"
	"github.com/sbraveyoung/gobog/src/config"
)

const defaultFeedLimit = 50

type atomFeed struct {
	XMLName xml.Name    `xml:"feed"`
	Xmlns   string      `xml:"xmlns,attr"`
	Title   string      `xml:"title"`
	Link    []atomLink  `xml:"link"`
	Updated string      `xml:"updated"`
	ID      string      `xml:"id"`
	Author  *atomAuthor `xml:"author,omitempty"`
	Entries []atomEntry `xml:"entry"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr,omitempty"`
	Type string `xml:"type,attr,omitempty"`
	Href string `xml:"href,attr"`
}

type atomAuthor struct {
	Name string `xml:"name"`
}

type atomEntry struct {
	Title     string      `xml:"title"`
	Link      atomLink    `xml:"link"`
	ID        string      `xml:"id"`
	Updated   string      `xml:"updated"`
	Published string      `xml:"published"`
	Summary   string      `xml:"summary,omitempty"`
	Content   *atomBody   `xml:"content,omitempty"`
	Author    *atomAuthor `xml:"author,omitempty"`
	Category  []atomCat   `xml:"category,omitempty"`
}

type atomBody struct {
	Type string `xml:"type,attr"`
	Body string `xml:",chardata"`
}

type atomCat struct {
	Term string `xml:"term,attr"`
}

func blogLocation() *time.Location {
	tz := strings.TrimSpace(config.C.Blog.Timezone)
	if tz == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		slog.Warn("invalid blog timezone, falling back to UTC", "timezone", tz, "err", err)
		return time.UTC
	}
	return loc
}

func parseBlogTime(value string, loc *time.Location) (time.Time, bool) {
	if value == "" {
		return time.Time{}, false
	}
	if parsed, err := time.ParseInLocation(articlepkg.TIME_LAYOUT, value, loc); err == nil {
		return parsed, true
	}
	return time.Time{}, false
}

func atomHandler(w http.ResponseWriter, r *http.Request) {
	feed := buildAtomFeed()
	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	w.Write([]byte(xml.Header))
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(feed); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func articleUpdatedTime(a *articlepkg.Article) time.Time {
	loc := blogLocation()
	for _, value := range []string{a.UpdatedTime, a.CreateTime} {
		if parsed, ok := parseBlogTime(value, loc); ok {
			return parsed
		}
	}
	return time.Time{}
}

func buildAtomFeed() atomFeed {
	loc := blogLocation()
	domain := strings.TrimRight(config.C.Blog.Domain, "/")

	type postRecord struct {
		article *articlepkg.Article
		updated time.Time
		created time.Time
	}
	var records []postRecord
	for _, a := range blog.Blog.AllPosts() {
		if a.IsPrivate() {
			// Private articles never reach the feed — subscribers shouldn't
			// see titles + summaries that the site itself hides behind
			// auth.
			continue
		}
		created, ok := parseBlogTime(a.CreateTime, loc)
		if !ok {
			created = time.Now().In(loc)
		}
		updated, ok := parseBlogTime(a.UpdatedTime, loc)
		if !ok {
			updated = created
		}
		records = append(records, postRecord{article: a, updated: updated, created: created})
	}

	sort.SliceStable(records, func(i, j int) bool {
		if !records[i].updated.Equal(records[j].updated) {
			return records[i].updated.After(records[j].updated)
		}
		if !records[i].created.Equal(records[j].created) {
			return records[i].created.After(records[j].created)
		}
		return records[i].article.URL < records[j].article.URL
	})

	limit := config.C.Blog.FeedLimit
	if limit <= 0 {
		limit = defaultFeedLimit
	}
	if len(records) > limit {
		records = records[:limit]
	}

	feedUpdated := time.Now().In(loc)
	if len(records) > 0 {
		feedUpdated = records[0].updated
	}

	feed := atomFeed{
		Xmlns:   "http://www.w3.org/2005/Atom",
		Title:   config.C.Blog.Title,
		ID:      domain + "/",
		Updated: feedUpdated.In(loc).Format(time.RFC3339),
		Link: []atomLink{
			{Rel: "alternate", Type: "text/html", Href: domain + "/"},
			{Rel: "self", Type: "application/atom+xml", Href: domain + "/atom.xml"},
		},
		Author: &atomAuthor{Name: config.C.Blog.Author},
	}

	for _, rec := range records {
		a := rec.article
		entry := atomEntry{
			Title:     a.Title,
			Link:      atomLink{Rel: "alternate", Type: "text/html", Href: domain + a.URL},
			ID:        domain + a.URL,
			Updated:   rec.updated.In(loc).Format(time.RFC3339),
			Published: rec.created.In(loc).Format(time.RFC3339),
			Summary:   a.Summary,
		}
		if a.Author != "" {
			entry.Author = &atomAuthor{Name: a.Author}
		}
		for _, tag := range a.Tags {
			entry.Category = append(entry.Category, atomCat{Term: tag})
		}
		feed.Entries = append(feed.Entries, entry)
	}
	return feed
}

type sitemapURL struct {
	XMLName xml.Name `xml:"url"`
	Loc     string   `xml:"loc"`
	LastMod string   `xml:"lastmod,omitempty"`
}

type sitemapSet struct {
	XMLName xml.Name     `xml:"urlset"`
	Xmlns   string       `xml:"xmlns,attr"`
	URLs    []sitemapURL `xml:"url"`
}

func sitemapHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Write([]byte(xml.Header))
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(buildSitemap()); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func buildSitemap() sitemapSet {
	loc := blogLocation()
	domain := strings.TrimRight(config.C.Blog.Domain, "/")
	urls := []sitemapURL{{Loc: domain + "/"}}
	all := append(blog.Blog.AllPosts(), blog.Blog.Articles(blog.BlogTypes["page"])...)
	for _, a := range all {
		if a.IsPrivate() {
			continue
		}
		lastmod := ""
		if updated := articleUpdatedTime(a); !updated.IsZero() {
			lastmod = updated.In(loc).Format("2006-01-02")
		}
		urls = append(urls, sitemapURL{Loc: domain + a.URL, LastMod: lastmod})
	}
	// AllPosts contains only leaves. Include the same public group landing
	// pages as the static export, excluding groups emptied by private filtering.
	// Synthetic groups have no authored updated_time, so omit their lastmod.
	var addGroups func(articlepkg.Articles)
	addGroups = func(list articlepkg.Articles) {
		for _, a := range list {
			if len(a.SubArticle) == 0 {
				continue
			}
			urls = append(urls, sitemapURL{Loc: domain + a.URL})
			addGroups(a.SubArticle)
		}
	}
	addGroups(withoutPrivate(blog.Blog.Groups()))
	urls = append(urls, sitemapURL{Loc: domain + "/archive"}, sitemapURL{Loc: domain + "/tag"})
	for _, t := range blog.Blog.Tags() {
		if len(withoutPrivate(blog.Blog.PostsByTag(t))) == 0 {
			continue
		}
		urls = append(urls, sitemapURL{Loc: domain + "/tag/" + tagPathEscape(t)})
	}
	return sitemapSet{Xmlns: "http://www.sitemaps.org/schemas/sitemap/0.9", URLs: urls}
}

func tagPathEscape(tag string) string {
	parts := strings.Split(tag, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func robotsHandler(w http.ResponseWriter, r *http.Request) {
	domain := strings.TrimRight(config.C.Blog.Domain, "/")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, "User-agent: *\nAllow: /\nDisallow: /__themes/\n\nSitemap: %s/sitemap.xml\n", domain)
}
