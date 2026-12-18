package auth

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
)

// cookiejar handles RFC 6265 matching. Save the original origin and attributes
// too, since Cookies(url) intentionally omits Path, Domain and expiration.
type entry struct {
	Origin string      `json:"origin"`
	Cookie http.Cookie `json:"cookie"`
}
type jar struct {
	*cookiejar.Jar
	mu      sync.Mutex
	records map[string]entry
}

func newJar(snapshot []byte) *jar {
	core, _ := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	j := &jar{Jar: core, records: make(map[string]entry)}
	var list []entry
	if len(snapshot) > 0 && json.Unmarshal(snapshot, &list) == nil {
		for _, e := range list {
			u, err := url.Parse(e.Origin)
			if err != nil || !allowed(u) {
				continue
			}
			j.SetCookies(u, []*http.Cookie{&e.Cookie})
		}
	}
	return j
}
func (j *jar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Jar.SetCookies(u, cookies)
	for _, c := range cookies {
		v := *c
		if v.Path == "" || v.Path[0] != '/' {
			v.Path = path.Dir(u.Path)
			if v.Path == "." {
				v.Path = "/"
			}
		}
		domain := strings.TrimPrefix(strings.ToLower(v.Domain), ".")
		if domain == "" {
			domain = u.Hostname()
		}
		key := domain + "\x00" + v.Path + "\x00" + v.Name
		if v.MaxAge > 0 {
			v.Expires = time.Now().Add(time.Second * time.Duration(v.MaxAge))
			v.MaxAge = 0
		}
		if v.MaxAge < 0 || !v.Expires.IsZero() && !v.Expires.After(time.Now()) {
			delete(j.records, key)
			continue
		}
		v.Raw = ""
		v.Unparsed = nil
		j.records[key] = entry{"https://" + u.Host, v}
	}
}
func (j *jar) snapshot() ([]byte, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	entries := make([]entry, 0, len(j.records))
	for _, k := range slices.Sorted(maps.Keys(j.records)) {
		e := j.records[k]
		if e.Cookie.Expires.IsZero() || e.Cookie.Expires.After(time.Now()) {
			entries = append(entries, e)
		}
	}
	return json.Marshal(entries)
}
