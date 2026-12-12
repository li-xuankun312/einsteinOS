package claudeweb

import "testing"

func TestAnAccountsSpentUsageCountIsARateLimit(t *testing.T) {
	body := `{"error":{"details":{"error_visibility":"user_facing"},"message":"您的账号当前的使用次数已达上限: 已使用40，预占中0，合计占用40/40，本次需要1，剩余0，请2099-12-05 16:17:45后重试或购买更高使用量的套餐。|Your account's current usage count has reached the upper limit"}}`
	if !isRateLimit(body) {
		t.Fatalf("not read as a rate limit: %s", body)
	}
	if isProxyThrottle(body) {
		t.Fatalf("read as the proxy's throttle: %s", body)
	}
	if parseRetryAfter(body) <= 0 {
		t.Fatalf("no time it resets: %s", body)
	}
	if !isRateLimit("Your account's current usage count has reached the upper limit") {
		t.Fatal("the English text not read as a rate limit")
	}
	for _, b := range []string{`{"error":{"message":"internal error"}}`, "使用次数统计"} {
		if isRateLimit(b) {
			t.Fatalf("read as a rate limit: %s", b)
		}
	}
}
