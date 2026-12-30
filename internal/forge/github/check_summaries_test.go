package github

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/forge"
)

var (
	shaA = strings.Repeat("a", 40)
	shaB = strings.Repeat("b", 40)
)

func summaryServer(t *testing.T, status int, reply string) (*Client, *[]map[string]string) {
	t.Helper()
	var requests []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string
			Variables map[string]string
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost || r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("request: %s %s %v", r.Method, r.URL.Path, err)
		}
		for name := range body.Variables {
			if !strings.Contains(body.Query, "$"+name+":") {
				t.Errorf("undeclared variable %s in %s", name, body.Query)
			}
		}
		requests = append(requests, body.Variables)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return newTestClient(t, srv, "tok"), &requests
}

func TestCheckSummaries(t *testing.T) {
	c, requests := summaryServer(t, http.StatusOK, `{"data":{
		"c0":{"object":{"statusCheckRollup":{"contexts":{
			"checkRunCountsByState":[{"state":"SUCCESS","count":3},{"state":"SKIPPED","count":1},{"state":"TIMED_OUT","count":1},{"state":"WAITING","count":1},{"state":"NEUTRAL","count":0}],
			"statusContextCountsByState":[{"state":"ERROR","count":1},{"state":"EXPECTED","count":1}]}}}},
		"c1":{"object":{"statusCheckRollup":null}},
		"c2":null,
		"c3":{"object":{"statusCheckRollup":null}},
		"c4":{"object":null}},
		"errors":[{"type":"NOT_FOUND","path":["c2"],"message":"gone"},{"type":"FORBIDDEN","path":["c3","object","statusCheckRollup"],"message":"no"}]}`)
	mixed, none := forge.Commit{Repo: "o/a", SHA: shaA}, forge.Commit{Repo: "o/b", SHA: shaB}
	got, _, err := c.CheckSummaries(t.Context(), []forge.Commit{mixed, none, {Repo: "o/gone", SHA: shaA}, {Repo: "o/secret", SHA: shaA}, {Repo: "o/a", SHA: shaB}, {Repo: "o/a", SHA: "abc"}, {Repo: "bad", SHA: shaA}})
	if err != nil || len(got) != 2 {
		t.Fatalf("unreadable commits must be left out: %+v %v", got, err)
	}
	if want := (forge.CheckSummary{State: forge.CIStateFailure, Failing: 2, Total: 8, Done: 6}); got[mixed] != want {
		t.Fatalf("mixed=%+v want %+v", got[mixed], want)
	}
	if want := (forge.CheckSummary{State: forge.CIStateUnknown}); got[none] != want {
		t.Fatalf("none=%+v", got[none])
	}
	if len(*requests) != 1 || len((*requests)[0]) != 15 || (*requests)[0]["n1"] != "b" || (*requests)[0]["s1"] != shaB {
		t.Fatalf("want one request without malformed commits: %v", *requests)
	}
}

func TestCheckSummariesFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		status  int
		reply   string
		limited bool
	}{
		"rate limited in the body": {http.StatusOK, `{"errors":[{"type":"RATE_LIMITED","message":"slow down"}]}`, true},
		"rate limited by status":   {http.StatusTooManyRequests, `{}`, true},
		"server error":             {http.StatusBadGateway, `{}`, false},
		"not found":                {http.StatusNotFound, `{}`, false},
		"rejected query":           {http.StatusOK, `{"errors":[{"message":"bad query"}]}`, false},
		"malformed":                {http.StatusOK, `{broken`, false},
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := summaryServer(t, tc.status, tc.reply)
			_, _, err := c.CheckSummaries(t.Context(), []forge.Commit{{Repo: "o/a", SHA: shaA}})
			if err == nil || errors.Is(err, forge.ErrRateLimited) != tc.limited {
				t.Fatalf("err=%v", err)
			}
		})
	}
	c, requests := summaryServer(t, http.StatusOK, `{}`)
	if got, _, err := c.CheckSummaries(t.Context(), nil); err != nil || len(got) != 0 || len(*requests) != 0 {
		t.Fatalf("nothing to read: %v %v %v", got, err, *requests)
	}
}
