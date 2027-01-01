package httpapi

import "testing"

// TestWebhookTenantUsername 验证从 webhook 请求体顶层提取租户用户名:
// username / user_name 均可;缺失或非法 → 空串(走主库,兼容 legacy 部署)。
func TestWebhookTenantUsername(t *testing.T) {
	cases := []struct {
		body string
		want string
	}{
		{`{"username":"alice","ref":"refs/heads/main"}`, "alice"},
		{`{"user_name":"bob"}`, "bob"},
		{`{"username":"  alice  "}`, "alice"},
		{`{"username":"alice","username":"eve"}`, "eve"}, // 重复键取后者(Go json 语义)
		{`{"ref":"refs/heads/main"}`, ""},
		{`{"username":"../etc"}`, ""},
		{`{"username":""}`, ""},
		{`not json`, ""},
	}
	for _, tc := range cases {
		if got := webhookTenantUsername([]byte(tc.body)); got != tc.want {
			t.Fatalf("webhookTenantUsername(%s) = %q, want %q", tc.body, got, tc.want)
		}
	}
}
