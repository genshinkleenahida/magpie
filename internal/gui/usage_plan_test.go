package gui

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

func TestUsagePlanReportSettingsSurviveAnotherSave(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	mux := http.NewServeMux()
	usagePlanRoutes(mux)
	request := func(method, route, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, route, bytes.NewBufferString(body)))
		return w
	}
	old := settings.Load()
	got := request("POST", "/api/usage/plan", `{"provider":"demo-plan","account":"name","plan":{"price":10,"pricePer":"week","quota":100,"quotaPer":"week"}}`)
	if got.Code != 200 {
		t.Fatalf("save = %d: %s", got.Code, got.Body)
	}
	if err := settings.Save(old); err != nil {
		t.Fatal(err)
	}
	got = request("GET", "/api/usage/plan?provider=demo-plan&account=NAME", "")
	if got.Code != 200 || !strings.Contains(got.Body.String(), `"quota":100`) {
		t.Fatalf("read after another settings save = %d: %s", got.Code, got.Body)
	}
	got = request("GET", "/api/usage/plan?provider=demo-plan&account=other", "")
	if got.Code != 200 || !strings.Contains(got.Body.String(), `"plan":null`) {
		t.Fatalf("read of another account = %d: %s", got.Code, got.Body)
	}
	got = request("POST", "/api/usage/plan", `{"provider":"demo-plan","account":"name","plan":{"price":10,"pricePer":"week","quota":0,"quotaPer":"week"}}`)
	if got.Code != http.StatusBadRequest {
		t.Fatalf("invalid allowance was accepted: %d %s", got.Code, got.Body)
	}
}
