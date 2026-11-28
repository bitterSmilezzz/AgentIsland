package uiassets

import (
	"errors"
	"net/http"
	"testing"
)

type fakeLogin struct {
	enabled  bool
	fail     error
	requests []bool
}

func (f *fakeLogin) IsEnabled() bool { return f.enabled }

func (f *fakeLogin) Set(enabled bool) error {
	f.requests = append(f.requests, enabled)
	if f.fail != nil {
		return f.fail
	}
	f.enabled = enabled
	return nil
}

func TestLaunchAtLoginReadsBackTheSystemState(t *testing.T) {
	api := fixtureAPI(t, 0)
	login := &fakeLogin{fail: errors.New("system refused")}
	api.Login = login
	logs := []string{}
	api.Logf = func(line string) { logs = append(logs, line) }
	response := postCommand(t, api, `{"cmd":"set_launch_at_login","args":{"enabled":true}}`)
	if response.Code != http.StatusOK || string(response.Body.Bytes()) != "false\n" {
		t.Fatalf("refused enable must report false: %d %s", response.Code, response.Body.String())
	}
	if len(logs) != 1 || len(login.requests) != 1 || !login.requests[0] {
		t.Fatalf("failure was not logged or requested: %v %v", logs, login.requests)
	}
	login.fail = nil
	response = postCommand(t, api, `{"cmd":"set_launch_at_login","args":{"enabled":true}}`)
	if response.Code != http.StatusOK || string(response.Body.Bytes()) != "true\n" {
		t.Fatalf("accepted enable: %d %s", response.Code, response.Body.String())
	}
	response = postCommand(t, api, `{"cmd":"launch_at_login_state","args":{}}`)
	if response.Code != http.StatusOK || string(response.Body.Bytes()) != "true\n" {
		t.Fatalf("state: %d %s", response.Code, response.Body.String())
	}
}

func TestLaunchAtLoginRejectsBadArgumentsAndMissingControl(t *testing.T) {
	api := fixtureAPI(t, 0)
	if response := postCommand(t, api, `{"cmd":"set_launch_at_login","args":{"enabled":true}}`); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing control: %d", response.Code)
	}
	api.Login = &fakeLogin{}
	for _, args := range []string{`{}`, `{"enabled":"yes"}`, `{"enabled":true,"extra":1}`} {
		response := postCommand(t, api, `{"cmd":"set_launch_at_login","args":`+args+`}`)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", args, response.Code, response.Body.String())
		}
	}
}
