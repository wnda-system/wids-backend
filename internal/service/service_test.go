package service

import (
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/wnda-system/wids-backend/internal/gen/api"
)

func TestPasswordHashVerify(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=") {
		t.Fatalf("not PHC argon2id: %s", h)
	}
	if ok, err := VerifyPassword("correct horse battery", h); err != nil || !ok {
		t.Fatalf("verify good: %v %v", ok, err)
	}
	if ok, _ := VerifyPassword("wrong", h); ok {
		t.Fatal("wrong password accepted")
	}
	h2, _ := HashPassword("correct horse battery")
	if h == h2 {
		t.Fatal("salt not random")
	}
	if _, err := VerifyPassword("x", "garbage"); err == nil {
		t.Fatal("expected error for garbage hash")
	}
	if _, err := VerifyPassword("x", "$argon2id$v=19$m=4294967295,t=1,p=1$AAAA$AAAA"); err == nil {
		t.Fatal("expected error for absurd memory cost")
	}
}

func TestRateLimiter(t *testing.T) {
	rl := NewRateLimiter(3, time.Minute)
	now := time.Now()
	rl.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if !rl.Allow("a") {
			t.Fatalf("attempt %d denied", i)
		}
	}
	if rl.Allow("a") {
		t.Fatal("4th attempt allowed")
	}
	if !rl.Allow("b") {
		t.Fatal("other key limited")
	}
	now = now.Add(2 * time.Minute)
	if !rl.Allow("a") {
		t.Fatal("window did not expire")
	}
}

func TestTokenHash(t *testing.T) {
	c, h, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	got, ok := HashCookie(c)
	if !ok || string(got) != string(h) {
		t.Fatal("cookie does not map to stored hash")
	}
	if _, ok := HashCookie("short"); ok {
		t.Fatal("short cookie accepted")
	}
}

func TestChunkID(t *testing.T) {
	good := []string{"capture_20261220_140500", "a", "x.y-z_1"}
	bad := []string{"", "..", "a..b", "../etc/passwd", "a/b", "a b", strings.Repeat("a", 129), "a\x00b"}
	for _, g := range good {
		if err := ValidateChunkID(g); err != nil {
			t.Errorf("%q rejected: %v", g, err)
		}
	}
	for _, b := range bad {
		if err := ValidateChunkID(b); err == nil {
			t.Errorf("%q accepted", b)
		}
	}
}

func TestDedupeWindows(t *testing.T) {
	a, b := 1.0, 2.0
	in := []api.FeatureWindow{
		{Win: 10, AScore: &a}, {Win: 11}, {Win: 10, AScore: &b},
	}
	out := DedupeWindows(in)
	if len(out) != 2 || out[0].Win != 10 || *out[0].AScore != 2.0 || out[1].Win != 11 {
		t.Fatalf("unexpected: %+v", out)
	}
}

func TestFilterWindows(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	day := int64(86400)
	in := []api.FeatureWindow{
		{Win: now.Unix() - 31*day}, // too old for 30 days
		{Win: now.Unix() - 29*day},
		{Win: now.Unix()},
		{Win: now.Unix() + day - 1},
		{Win: now.Unix() + day + 5}, // too far ahead
	}
	out := FilterWindows(in, now, 30)
	if len(out) != 3 {
		t.Fatalf("want 3 accepted, got %d: %+v", len(out), out)
	}
}

func TestDedupeAlertsKeepsLargestEnd(t *testing.T) {
	in := []api.EdgeAlert{
		{EdgeEventId: "e1", End: 100}, {EdgeEventId: "e2", End: 5},
		{EdgeEventId: "e1", End: 120}, {EdgeEventId: "e1", End: 110},
	}
	out := DedupeAlerts(in)
	if len(out) != 2 || out[0].End != 120 || out[1].EdgeEventId != "e2" {
		t.Fatalf("unexpected: %+v", out)
	}
}

func TestValidateMetrics(t *testing.T) {
	if m, err := ValidateMetrics([]string{"frames", "a_score", "frames"}); err != nil || len(m) != 2 {
		t.Fatalf("%v %v", m, err)
	}
	for _, bad := range []string{"Frames", "a-b", "x'; drop table", "", "a b"} {
		if _, err := ValidateMetrics([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestPickStep(t *testing.T) {
	from := time.Unix(0, 0)
	if s := PickStep(from, from.Add(3000*time.Second), nil); s != 10 {
		t.Errorf("default step = %d", s)
	}
	if s := PickStep(from, from.Add(60*time.Second), nil); s != 1 {
		t.Errorf("min step = %d", s)
	}
	five := 5
	if s := PickStep(from, from.Add(100*time.Second), &five); s != 5 {
		t.Errorf("explicit step = %d", s)
	}
	one := 1
	if s := PickStep(from, from.Add(1_000_000*time.Second), &one); 1_000_000/s > maxBuckets {
		t.Errorf("too many buckets, step %d", s)
	}
}

func TestHubFanOutAndDropSlow(t *testing.T) {
	h := NewHub("", nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	fast, slow := h.Subscribe(), h.Subscribe()
	for i := 0; i < subBuffer+1; i++ {
		h.Publish(api.Alert{Id: int64(i)})
		select { // fast subscriber keeps up
		case <-fast.C:
		default:
			t.Fatal("fast subscriber got nothing")
		}
	}
	if h.SubscriberCount() != 1 {
		t.Fatalf("slow subscriber not dropped, count=%d", h.SubscriberCount())
	}
	n := 0
	for range slow.C { // channel was closed by the drop
		n++
	}
	if n != subBuffer {
		t.Fatalf("slow got %d buffered alerts", n)
	}
	h.Unsubscribe(fast)
	h.Unsubscribe(fast) // idempotent
	if h.SubscriberCount() != 0 {
		t.Fatal("subscribers left")
	}
}
