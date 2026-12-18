package signweb

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/lifuyue/xmu-cli/internal/checkin"
	"github.com/lifuyue/xmu-cli/internal/relay"
	"github.com/lifuyue/xmu-cli/internal/school"
)

// The phone only sees explicitly selected fields. Never serialize a service
// snapshot, member, vault record or signed URL as part of the home response.
func (s *Server) home(ctx context.Context, w http.ResponseWriter, d deviceRecord) {
	st, ok := s.state(ctx, w)
	if !ok {
		return
	}
	var edge, last time.Time
	watching, bad := false, 0
	for _, v := range st.Accounts {
		if v["window"] == true {
			watching = true
		}
		if v["status"] != "watching" && v["status"] != "idle" {
			bad++
		}
		if when := school.ParseTime(v["boundary"]); !when.IsZero() && (edge.IsZero() || when.Before(edge)) {
			edge = when
		}
		if checked := school.ParseTime(v["last_check"]); checked.After(last) {
			last = checked
		}
	}
	rooms := Rows{}
	for _, v := range st.Links {
		id, _, e := relay.PageKey(s.origin, school.Str(v["url"]))
		if e != nil || !s.rooms.Active(id) {
			continue
		}
		rooms = append(rooms, Row{"key": id, "id": v["id"], "course": v["course"], "type": v["type"], "pending": v["pending"], "already": v["already"], "started": millis(school.ParseTime(v["started"])), "expires": school.ParseTime(v["expires"]).UnixMilli()})
	}
	results := publicResults(ctx, st.Last)
	write(w, 200, Row{
		"name": d.Name, "expires": d.Until.UnixMilli(), "now": time.Now().UnixMilli(),
		"running": true, "watching": watching, "boundary": millis(edge), "checked": millis(last),
		"refreshed": millis(st.Refreshed), "count": len(st.Accounts), "attention": bad, "rooms": rooms, "results": results,
	})
}
func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func (s *Server) selectRoom(ctx context.Context, w http.ResponseWriter, id string, share bool) {
	st, ok := s.state(ctx, w)
	if !ok {
		return
	}
	for _, v := range st.Links {
		link := school.Str(v["url"])
		key, raw, e := relay.PageKey(s.origin, link)
		if e != nil || id != key || !s.rooms.Active(id) {
			continue
		}
		expires := school.ParseTime(v["expires"]).UnixMilli()
		if share {
			write(w, 200, Row{"url": link, "expires": expires})
			return
		}
		write(w, 200, Row{"key": raw, "expires": expires})
		return
	}
	failure(w, 410, "closed")
}

func publicResults(ctx context.Context, records Rows) Rows {
	out := Rows{}
	if len(records) == 0 {
		return out
	}
	members, _ := checkin.Members(ctx, "", false)
	type binding struct{ key, label string }
	labels := map[string]binding{}
	for i, p := range members {
		labels[p.Name] = binding{p.Key, fmt.Sprintf("账号 %d", i+1)}
	}
	// A lost response may have been positively reconciled after the initial
	// receipt. Only a matching, currently enrolled profile can upgrade it.
	receipts, _ := checkin.Receipts(ctx, members)
	verified := map[string]bool{}
	for _, r := range receipts {
		if r["verified"] == true {
			verified[checkin.From(r).Key()+"/"+school.Str(r["profile"])] = true
		}
	}
	for _, r := range records {
		if len(out) >= 12 {
			break
		}
		at := school.ParseTime(r["at"])
		if at.IsZero() || time.Since(at) > 30*24*time.Hour || r["status"] == "closed" {
			continue
		}
		people := Rows{}
		confirmed, failed := school.Int(r["confirmed"]), school.Int(r["failed"])
		if raw, ok := r["details"].([]any); ok {
			for _, x := range raw {
				v, ok := x.(Row)
				if !ok {
					continue
				}
				name := school.Str(v["profile"])
				label, known := labels[name]
				if !known || label.key != v["binding"] {
					continue
				}
				status := school.Str(v["status"])
				if v["verified"] == true {
					status = "verified"
				} else if verified[checkin.From(r).Key()+"/"+name] {
					status = "verified"
					confirmed++
					failed = max(0, failed-1)
				} else if !slices.Contains([]string{"rejected", "unverified", "auth_required", "invalid", "rate_limited", "location_missing", "not_active"}, status) {
					status = "unverified"
				}
				people = append(people, Row{"label": label.label, "status": status})
			}
		}
		out = append(out, Row{"at": at.UnixMilli(), "id": r["id"], "type": r["type"], "course": r["course"], "confirmed": confirmed, "failed": failed, "people": people})
	}
	return out
}
