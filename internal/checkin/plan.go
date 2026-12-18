package checkin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"time"

	"github.com/lifuyue/xmu-cli/internal/auth"
	"github.com/lifuyue/xmu-cli/internal/school"
)

type Target struct {
	CID  int    `json:"course_id"`
	ID   int    `json:"id"`
	Mode string `json:"type"`
}

func From(r Row) Target {
	return Target{school.Int(r["course_id"]), school.Int(r["id"]), school.Str(r["type"])}
}
func (t Target) Key() string { return fmt.Sprintf("%d/%d/%s", t.CID, t.ID, t.Mode) }
func (t Target) valid() bool {
	return t.CID > 0 && t.ID > 0 && slices.Contains([]string{"number", "qr", "radar"}, t.Mode)
}

type Plan struct {
	Target
	Course  string
	Title   string
	Started time.Time
	People  []Member
	Already int
}

func (p Plan) Summary() Row {
	return Row{"id": p.ID, "course": p.Course, "course_id": p.CID, "type": p.Mode, "pending": len(p.People), "already": p.Already}
}
func (p Plan) Names() []string {
	names := make([]string, 0, len(p.People))
	for _, a := range p.People {
		names = append(names, a.Name)
	}
	return names
}
func Plans(obs []Observation, mode string) []Plan {
	groups := map[Target]*Plan{}
	for _, v := range obs {
		if v.Err != nil {
			continue
		}
		counts := map[int]int{}
		for _, r := range v.Rows {
			if r["active"] == true {
				counts[school.Int(r["id"])]++
			}
		}
		for _, r := range v.Rows {
			t := From(r)
			if !t.valid() || counts[t.ID] != 1 || r["active"] != true || mode != "" && t.Mode != mode {
				continue
			}
			if _, e := school.PickSign(Rows{r}, "", t.ID, t.Mode); e != nil && r["signed"] != true {
				continue
			}
			p := groups[t]
			if p == nil {
				p = &Plan{Target: t, Course: school.Str(r["course"]), Title: school.Str(r["title"]), Started: school.ParseTime(r["time"])}
				groups[t] = p
			}
			if r["signed"] == true {
				p.Already++
				continue
			}
			p.Course = school.Str(r["course"])
			p.People = append(p.People, v.Member)
		}
	}
	out := make([]Plan, 0, len(groups))
	for _, p := range groups {
		if len(p.People) > 0 {
			// Polling batches and timetable order must not rotate a valid link.
			sort.Slice(p.People, func(i, j int) bool { return p.People[i].Name < p.People[j].Name })
			out = append(out, *p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	return out
}
func Choose(obs []Observation, mode string) (Plan, error) {
	all := Plans(obs, mode)
	switch len(all) {
	case 0:
		for _, o := range obs {
			if o.Err != nil {
				return Plan{}, o.Err
			}
		}
		return Plan{}, ErrMissing
	case 1:
		return all[0], nil
	default:
		return Plan{}, ErrAmbiguous
	}
}

func Listing(obs []Observation) (Rows, []string, error) {
	out := Rows{}
	var warnings []string
	good := false
	var last error
	for _, v := range obs {
		if v.Err != nil {
			warnings = append(warnings, v.Member.Name+" · "+Reason(v.Err))
			last = v.Err
			continue
		}
		good = true
		for _, r := range v.Rows {
			c := maps.Clone(r)
			c["profile"] = v.Member.Name
			out = append(out, c)
		}
	}
	if !good && last != nil {
		return nil, nil, last
	}
	return out, warnings, nil
}

type record struct {
	Target
	At     time.Time `json:"at"`
	Status string    `json:"status"`
}
type ledger map[string]record

func history(ctx context.Context, p Member) (ledger, error) {
	d, e := p.open(ctx)
	if e != nil {
		return nil, e
	}
	defer d.Close()
	v := ledger{}
	b, e := d.ReadPrivate("receipts")
	if os.IsNotExist(e) {
		return v, nil
	}
	if e != nil {
		return nil, e
	}
	if err := json.Unmarshal(b, &v); err != nil || v == nil {
		return nil, errors.New("签到记录格式异常，已暂停写入")
	}
	return v, nil
}
func Receipts(ctx context.Context, members []Member) (Rows, error) {
	out := Rows{}
	for _, p := range members {
		v, err := history(ctx, p)
		if err != nil {
			return nil, err
		}
		for _, r := range v {
			if time.Since(r.At) > 30*24*time.Hour {
				continue
			}
			out = append(out, Row{"profile": p.Name, "at": r.At.In(school.China).Format(time.RFC3339), "course_id": r.CID, "id": r.ID, "type": r.Mode, "status": r.Status, "verified": r.Status == "verified"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return school.Str(out[i]["at"]) > school.Str(out[j]["at"]) })
	return out, nil
}
func (v ledger) save(ctx context.Context, p Member, t Target, state string) error {
	d, e := p.open(ctx)
	if e != nil {
		return e
	}
	defer d.Close()
	now := time.Now().UTC()
	for k, r := range v {
		if now.Sub(r.At) > 30*24*time.Hour {
			delete(v, k)
		}
	}
	v[t.Key()] = record{t, now, state}
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return d.WritePrivate("receipts", b)
}

// Re-read the exact session for every member. Only members present in the
// immutable initial selection can participate, even if configuration changes.
func (m *Manager) one(ctx context.Context, p Member, plan Plan, in school.SignInput, dry bool) (Row, error) {
	result := plan.Summary()
	result["profile"] = p.Name
	result["dry_run"] = dry
	result["verified"] = false
	err := m.run(ctx, p, func(h *school.Hub) error {
		rows, e := h.SignList()
		if e != nil {
			return e
		}
		same := school.Select(rows, func(r Row) bool { return school.Int(r["id"]) == plan.ID && r["active"] == true })
		if len(same) != 1 || From(same[0]) != plan.Target {
			result["status"] = "changed"
			return ErrChanged
		}
		if same[0]["signed"] == true {
			if !dry {
				reconcileHistory(ctx, p, same)
			}
			result["status"] = "already"
			result["verified"] = true
			return nil
		}
		live, e := school.PickSign(same, fmt.Sprint(plan.CID), plan.ID, plan.Mode)
		if e != nil {
			result["status"] = "unavailable"
			return e
		}
		if plan.Mode == "radar" && in.Lat == nil && in.Lon == nil {
			if h.Location == nil {
				result["status"] = "location_missing"
				return errors.New("需要提供位置，或为档案设置当前位置")
			}
			in.Lat = &h.Location[0]
			in.Lon = &h.Location[1]
		}
		if _, _, e = school.SignPayload(live, in, h.Device); e != nil {
			result["status"] = "invalid"
			return e
		}
		log, e := history(ctx, p)
		if e != nil {
			return e
		}
		prev := log[plan.Key()]
		switch prev.Status {
		case "verified", "unverified", "sending":
			result["status"] = "unverified"
			return school.ErrUnverified
		}
		if dry {
			result["status"] = "preview"
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e = log.save(ctx, p, plan.Target, "sending"); e != nil {
			return e
		}
		answer, e := h.Answer(live, in, false)
		state := "verified"
		if e != nil {
			state = "rejected"
			if errors.Is(e, school.ErrUnverified) || errors.Is(e, auth.ErrNetwork) || ctx.Err() != nil {
				state = "unverified"
				e = school.ErrUnverified
			}
			result["status"] = state
		} else {
			result["verified"] = true
			result["status"] = answer["status"]
		}
		if er := log.save(context.Background(), p, plan.Target, state); er != nil {
			result["receipt_saved"] = false
		}
		return e
	})
	if err != nil {
		if result["status"] == nil {
			result["status"] = Reason(err)
		}
		result["error"] = Reason(err)
	}
	return result, err
}

type Batch struct {
	Rows      Rows
	Confirmed int
	Failed    int
	Err       error
}

func (b Batch) Message() string {
	if b.Failed == 0 {
		return fmt.Sprintf("课程中心已核实 %d 个账号的签到状态。", b.Confirmed)
	}
	return fmt.Sprintf("已核实 %d 个账号，%d 个未确认。请查看逐人回执，勿重复提交。", b.Confirmed, b.Failed)
}
func (m *Manager) Dispatch(ctx context.Context, p Plan, in school.SignInput, dry bool) Batch {
	if !p.valid() || len(p.People) == 0 {
		return Batch{Err: ErrMissing}
	}
	b := Batch{Rows: make(Rows, len(p.People))}
	errs := make([]error, len(b.Rows))
	bounded(len(p.People), func(i int) { b.Rows[i], errs[i] = m.one(ctx, p.People[i], p, in, dry) })
	for i, e := range errs {
		if e != nil {
			b.Failed++
			if b.Err == nil || errors.Is(e, school.ErrUnverified) {
				b.Err = e
			}
		}
		if b.Rows[i]["verified"] == true {
			b.Confirmed++
		}
	}
	if b.Failed > 0 && len(p.People) > 1 && !errors.Is(b.Err, school.ErrUnverified) {
		b.Err = ErrPartial
	}
	return b
}

// Late success may arrive after a lost PUT response. Reconcile solely from
// a positive school record without sending the answer again.
func reconcileHistory(ctx context.Context, p Member, rows Rows) {
	var log ledger
	for _, r := range rows {
		if r["signed"] != true {
			continue
		}
		if log == nil {
			var err error
			log, err = history(ctx, p)
			if err != nil || len(log) == 0 {
				return
			}
		}
		target := From(r)
		state := log[target.Key()].Status
		if state == "sending" || state == "unverified" {
			_ = log.save(ctx, p, target, "verified")
		}
	}
}
