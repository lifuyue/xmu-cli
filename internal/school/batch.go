package school

import (
	"errors"
	"sync"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

type readResult struct {
	rows Rows
	err  error
}

// independentReads limits LNT fan-out. The parent is the only client allowed
// to renew a session. Never use this with JW (rotating cookies) or mutations.
func (h *Hub) independentReads(ids []int, query func(*Hub, int) (Rows, error)) ([]readResult, error) {
	out := make([]readResult, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	if h.C.UserID == 0 {
		if e := h.C.LNTIdentity(h.Ctx, true); e != nil {
			return nil, e
		}
	}
	renewed := false
	const size = 3
	for start := 0; start < len(ids); start += size {
		if e := h.Ctx.Err(); e != nil {
			return nil, e
		}
		end := min(start+size, len(ids))
		var wg sync.WaitGroup
		read := func(i int) {
			child := New(h.Ctx, h.C.Reader())
			child.Now = h.Now
			out[i].rows, out[i].err = query(child, ids[i])
		}
		for i := start; i < end; i++ {
			wg.Go(func() { read(i) })
		}
		wg.Wait()
		for i := start; i < end; i++ {
			if fatalRead(out[i].err) {
				return nil, out[i].err
			}
		}
		expired := false
		for _, v := range out[start:end] {
			if errors.Is(v.err, auth.ErrExpired) {
				expired = true
			}
		}
		if expired {
			if renewed {
				return nil, auth.ErrExpired
			}
			if err := h.C.LNTIdentity(h.Ctx, true); err != nil {
				return nil, err
			}
			renewed = true
			for i := start; i < end; i++ {
				if !errors.Is(out[i].err, auth.ErrExpired) {
					continue
				}
				read(i)
				if fatalRead(out[i].err) || errors.Is(out[i].err, auth.ErrExpired) {
					return nil, out[i].err
				}
			}
		}
	}
	if e := h.Ctx.Err(); e != nil {
		return nil, e
	}
	return out, nil
}
