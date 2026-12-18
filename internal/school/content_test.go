package school

import (
	"errors"
	"net/http"
	"testing"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

func TestQuizReviewRequiresPublishedPersonalSubmission(t *testing.T) {
	for _, scenario := range []string{"hidden", "unknown", "wrong-user", "mismatch", "ready"} {
		t.Run(scenario, func(t *testing.T) {
			detail := 0
			h := withServer(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/api/exams/101":
					if scenario == "hidden" {
						return reply(`{"id":101,"is_announce_answer_time_passed":false}`)
					}
					return reply(`{"id":101,"is_announce_answer_time_passed":true}`)
				case "/api/exams/101/submissions":
					if scenario == "hidden" {
						t.Error("looked up a hidden exam")
					}
					return reply(`{"submissions":[{"id":10,"user_id":7},{"id":12,"user_id":9}]}`)
				case "/api/exams/101/submissions/10":
					detail++
					if scenario == "wrong-user" {
						return reply(`{"submission_id":10,"user_id":8}`)
					}
					if scenario == "mismatch" {
						return reply(`{"submission_id":15,"user_id":7}`)
					}
					return reply(`{"submission_id":10,"user_id":7,"subjects_data":{"subjects":[{"id":1,"description":"<p>Example</p>"}]},"submission_data":{"subjects":[{"subject_id":1,"answer":"test"}]}}`)
				default:
					t.Error("unintended query")
					return reply("{}")
				}
			})
			id := 10
			if scenario == "unknown" {
				id = 12
			}
			got, e := h.QuizReview(101, id)
			if scenario == "ready" {
				if e != nil || len(got) != 1 || got[0]["question"] != "Example" || got[0]["my_answer"] != "test" {
					t.Fatal("invalid review", e)
				}
			} else if e == nil || len(got) != 0 {
				t.Fatal("private data disclosed")
			}
			if (scenario == "unknown" || scenario == "hidden") && detail != 0 {
				t.Fatal("looked up unreleased or unrelated submission")
			}
			if scenario == "wrong-user" && !errors.Is(e, auth.ErrDenied) {
				t.Fatal("missed ownership mismatch")
			}
		})
	}
}

func TestReadOnlyInbox(t *testing.T) {
	h := withServer(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/ntf/users/7/notifications" || r.URL.Query().Get("limit") != "500" {
			t.Error("wrong user or limit")
		}
		return reply(`{"unread_count":1,"notifications":[{"id":1,"unread":true,"payload":{"activity_title":"Example","activity_id":3}},{"id":2,"unread":false,"payload":{}}]}`)
	})
	r, e := h.Inbox(1000, true)
	if e != nil || len(r) != 1 || r[0]["title"] != "Example" || Int(r[0]["activity_id"]) != 3 {
		t.Fatal("bad inbox normalization", e)
	}
}
