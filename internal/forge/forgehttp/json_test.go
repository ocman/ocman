package forgehttp

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/ocman/ocman/internal/forge"
)

func fakeFetch(body string, status int, err error) Fetch {
	return func(context.Context, string) ([]byte, forge.RateLimit, int, error) {
		return []byte(body), forge.RateLimit{Limited: status == http.StatusTooManyRequests}, status, err
	}
}

func TestList(t *testing.T) {
	ctx := context.Background()
	keepEven := func(n int) (int, bool) { return n * 10, n%2 == 0 }
	got, received, _, err := List(ctx, fakeFetch(`[1,2,3,4]`, http.StatusOK, nil), "/x", "x", keepEven)
	if err != nil || received != 4 || !reflect.DeepEqual(got, []int{20, 40}) {
		t.Fatalf("got %v of %d, %v", got, received, err)
	}
	got, _, rl, err := List(ctx, fakeFetch(``, http.StatusTooManyRequests, nil), "/x", "x", keepEven)
	if err != nil || got != nil || !rl.Limited {
		t.Fatalf("429: got %v, %+v, %v", got, rl, err)
	}
	var re *ResponseError
	if _, _, _, err := List(ctx, fakeFetch(``, http.StatusNotFound, nil), "/x", "x", keepEven); !errors.As(err, &re) {
		t.Fatalf("404: %v", err)
	}
}

func TestCurrentUser(t *testing.T) {
	ctx := context.Background()
	if _, err := CurrentUser(ctx, fakeFetch(``, http.StatusOK, nil), "h", "/user", ""); !errors.Is(err, forge.ErrUnauthenticated) {
		t.Fatalf("no token: %v", err)
	}
	got, err := CurrentUser(ctx, fakeFetch(`{"login":"me"}`, http.StatusOK, nil), "h", "/user", "t")
	if err != nil || got != (forge.CurrentUser{Host: "h", Login: "me"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		if _, err := CurrentUser(ctx, fakeFetch(``, status, nil), "h", "/user", "t"); !errors.Is(err, forge.ErrUnauthenticated) {
			t.Fatalf("%d: %v", status, err)
		}
	}
	var re *ResponseError
	if _, err := CurrentUser(ctx, fakeFetch(``, http.StatusNotFound, nil), "h", "/user", "t"); !errors.As(err, &re) {
		t.Fatalf("404: %v", err)
	}
}
