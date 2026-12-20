package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDecodeInput(t *testing.T) {
	t.Parallel()
	type input struct {
		Repo string `json:"repo"`
	}
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "valid", input: `{"repo":"app"}`, want: "app"},
		{name: "unknown field", input: `{"repo":"app","owner":"x"}`, wantErr: true},
		{name: "duplicate field", input: `{"repo":"a","repo":"b"}`, wantErr: true},
		{name: "not an object", input: `["secret-value"]`, wantErr: true},
		{name: "wrong type", input: `{"repo":42}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got input
			err := DecodeInput(json.RawMessage(tt.input), &got)
			if tt.wantErr {
				if err == nil {
					t.Fatal("want an error")
				}
				if strings.Contains(err.Error(), "secret-value") {
					t.Errorf("error quotes the input: %v", err)
				}
				return
			}
			if err != nil || got.Repo != tt.want {
				t.Errorf("got %q, %v", got.Repo, err)
			}
		})
	}
}

func TestEncodeOutput(t *testing.T) {
	t.Parallel()
	out, err := EncodeOutput(struct {
		Name string `json:"name"`
		Note string `json:"note,omitempty"`
	}{Name: "app"})
	if err != nil || out != `{"name":"app"}` {
		t.Errorf("got %q, %v", out, err)
	}
}
