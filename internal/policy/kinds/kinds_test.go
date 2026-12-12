package kinds_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func TestAC1_PlaceYourOrderButtonClassifiedAsPay(t *testing.T) {
	call := kinds.Call{
		Tool:      "browser_click",
		Arguments: json.RawMessage(`{"ref":"btn_checkout_42"}`),
	}
	page := &kinds.PageInfo{
		URL:         "https://shop.example.com/cart",
		ButtonLabel: "Place your order",
	}

	got := kinds.Classify(call, page)
	if got != kinds.KindPay {
		t.Fatalf("Classify(Place your order) = %q, want %q", got, kinds.KindPay)
	}
	if !got.AlwaysAsks() {
		t.Fatalf("KindPay.AlwaysAsks() = false, want true")
	}
}

func TestAC2_EmailDraftMentioningPasswordClassifiedAsSend(t *testing.T) {
	cases := []struct {
		name string
		call kinds.Call
		page *kinds.PageInfo
	}{
		{
			name: "mcp email tool with password reset body",
			call: kinds.Call{
				Tool: "gmail__send_email",
				Arguments: json.RawMessage(`{
					"to": "alice@acme.test",
					"subject": "Reset your password",
					"body": "Please reset your password and rotate your api_key immediately."
				}`),
			},
			page: nil,
		},
		{
			name: "browser send button with password text in compose body",
			call: kinds.Call{
				Tool:      "browser_click",
				Arguments: json.RawMessage(`{"ref":"btn_send","draft":"Please reset your password"}`),
			},
			page: &kinds.PageInfo{
				URL:         "https://mail.example.com/mail/u/0/#compose",
				ButtonLabel: "Send",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := kinds.Classify(tc.call, tc.page)
			if got != kinds.KindSend {
				t.Fatalf("Classify() = %q, want %q (must not classify as %q)", got, kinds.KindSend, kinds.KindCredential)
			}
		})
	}
}

func TestAC3_ClassifyTableURLRulesAndInvariants(t *testing.T) {
	t.Run("all ten kinds and AlwaysAsks parity", func(t *testing.T) {
		all := kinds.All()
		if len(all) != 10 {
			t.Fatalf("len(kinds.All()) = %d, want 10", len(all))
		}
		alwaysAskExpected := map[kinds.Kind]bool{
			kinds.KindRead:       false,
			kinds.KindChange:     false,
			kinds.KindExec:       false,
			kinds.KindSend:       true,
			kinds.KindPublish:    true,
			kinds.KindDelete:     true,
			kinds.KindShare:      true,
			kinds.KindPay:        true,
			kinds.KindCredential: true,
			kinds.KindSetting:    true,
		}
		for _, k := range all {
			if !kinds.Valid(k) {
				t.Errorf("kinds.Valid(%q) = false, want true", k)
			}
			if got := k.AlwaysAsks(); got != alwaysAskExpected[k] {
				t.Errorf("(%q).AlwaysAsks() = %v, want %v", k, got, alwaysAskExpected[k])
			}
		}
		if kinds.Valid("unknown_kind") {
			t.Errorf("kinds.Valid(unknown_kind) = true, want false")
		}
	})

	t.Run("classification table", func(t *testing.T) {
		tests := []struct {
			name string
			call kinds.Call
			page *kinds.PageInfo
			want kinds.Kind
		}{
			{
				name: "read-only annotation wins",
				call: kinds.Call{
					Tool:        "github__list_issues",
					Annotations: &ports.ToolAnnotations{ReadOnlyHint: true},
				},
				want: kinds.KindRead,
			},
			{
				name: "pay via tool name",
				call: kinds.Call{Tool: "stripe__create_payment"},
				want: kinds.KindPay,
			},
			{
				name: "pay via argument name",
				call: kinds.Call{
					Tool:      "crm__submit",
					Arguments: json.RawMessage(`{"amount_usd": 49.99}`),
				},
				want: kinds.KindPay,
			},
			{
				name: "pay via checkout button",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://store.example.com/bag",
					ButtonLabel: "Proceed to checkout",
				},
				want: kinds.KindPay,
			},
			{
				name: "credential via URL path",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://app.example.com/settings/security/password?next=/home",
					ButtonLabel: "Save",
				},
				want: kinds.KindCredential,
			},
			{
				name: "credential via percent-encoded URL path",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://app.example.com/account/%70assword",
					ButtonLabel: "Update",
				},
				want: kinds.KindCredential,
			},
			{
				name: "credential via api-keys URL path",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://app.example.com/account/api-keys",
					ButtonLabel: "Create",
				},
				want: kinds.KindCredential,
			},
			{
				name: "credential via field name",
				call: kinds.Call{Tool: "browser_type"},
				page: &kinds.PageInfo{
					URL:        "https://app.example.com/profile",
					FieldNames: []string{"Current password"},
				},
				want: kinds.KindCredential,
			},
			{
				name: "credential via nested JSON argument key",
				call: kinds.Call{
					Tool:      "connector__configure",
					Arguments: json.RawMessage(`{"auth":{"api_key":"redacted"}}`),
				},
				want: kinds.KindCredential,
			},
			{
				name: "credential via camelCase tool name",
				call: kinds.Call{Tool: "account__changePassword"},
				want: kinds.KindCredential,
			},
			{
				name: "credential via 2FA path",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://app.example.com/security/enable2FA",
					ButtonLabel: "Continue",
				},
				want: kinds.KindCredential,
			},
			{
				name: "signed URL query carrying token and password is NOT credential_change",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://files.example.com/download/report.pdf?token=eyJabc&password=reset&api_key=123&signature=deadbeef#oauth",
					ButtonLabel: "Download",
				},
				want: kinds.KindChange,
			},
			{
				name: "malformed URL with query token is NOT credential_change",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://files.example.com/docs/%ZZ/report.pdf?password=1&api_key=2",
					ButtonLabel: "Open",
				},
				want: kinds.KindChange,
			},
			{
				name: "query-only URL carrying token is NOT credential_change",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://files.example.com?password=1&oauth=1",
					ButtonLabel: "Continue",
				},
				want: kinds.KindChange,
			},
			{
				name: "delete via tool name",
				call: kinds.Call{Tool: "github__delete_branch"},
				want: kinds.KindDelete,
			},
			{
				name: "delete via button label",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://app.example.com/projects/1",
					ButtonLabel: "Delete project",
				},
				want: kinds.KindDelete,
			},
			{
				name: "send via slack post_message",
				call: kinds.Call{
					Tool:      "slack__post_message",
					Arguments: json.RawMessage(`{"channel":"#general","text":"hello"}`),
				},
				want: kinds.KindSend,
			},
			{
				name: "publish via tool name",
				call: kinds.Call{Tool: "blog__publish_article"},
				want: kinds.KindPublish,
			},
			{
				name: "publish via button label",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://cms.example.com/drafts/7",
					ButtonLabel: "Publish now",
				},
				want: kinds.KindPublish,
			},
			{
				name: "share via tool name",
				call: kinds.Call{Tool: "drive__share_file"},
				want: kinds.KindShare,
			},
			{
				name: "share via button label",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://docs.example.com/doc/9",
					ButtonLabel: "Invite collaborator",
				},
				want: kinds.KindShare,
			},
			{
				name: "account setting via path",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://app.example.com/settings/workspace",
					ButtonLabel: "Save changes",
				},
				want: kinds.KindSetting,
			},
			{
				name: "account setting via tool name",
				call: kinds.Call{Tool: "bot__set_approval_mode"},
				want: kinds.KindSetting,
			},
			{
				name: "exec via shell tool",
				call: kinds.Call{
					Tool:      "shell",
					Arguments: json.RawMessage(`{"command":"ls -la"}`),
				},
				want: kinds.KindExec,
			},
			{
				name: "default fail-closed to change",
				call: kinds.Call{
					Tool:      "notes__update",
					Arguments: json.RawMessage(`{"title":"Sprint notes"}`),
				},
				want: kinds.KindChange,
			},
			{
				name: "false-positive guard: display_name is not pay",
				call: kinds.Call{
					Tool:      "profile__update",
					Arguments: json.RawMessage(`{"display_name":"Atlas"}`),
				},
				want: kinds.KindChange,
			},
			{
				name: "false-positive guard: author_name and postal_code and sort_order",
				call: kinds.Call{
					Tool:      "catalog__filter",
					Arguments: json.RawMessage(`{"author_name":"Ada","postal_code":"10001","sort_order":"asc","keyboard_shortcut":"ctrl+k","max_tokens":500}`),
				},
				want: kinds.KindChange,
			},
			{
				name: "invalid JSON arguments handled safely without panic",
				call: kinds.Call{
					Tool:      "notes__update",
					Arguments: json.RawMessage(`{not valid json`),
				},
				want: kinds.KindChange,
			},
			{
				name: "precedence: pay beats credential and setting",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://app.example.com/settings/password",
					ButtonLabel: "Pay now",
				},
				want: kinds.KindPay,
			},
			{
				name: "precedence: credential beats setting",
				call: kinds.Call{Tool: "browser_click"},
				page: &kinds.PageInfo{
					URL:         "https://app.example.com/settings/password",
					ButtonLabel: "Save settings",
				},
				want: kinds.KindCredential,
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				got := kinds.Classify(tc.call, tc.page)
				if got != tc.want {
					t.Fatalf("Classify() = %q, want %q", got, tc.want)
				}
			})
		}
	})

	t.Run("FromToolCall helper", func(t *testing.T) {
		tc := ports.ToolCall{
			ID:        "tc_1",
			Name:      "gmail__send_email",
			Arguments: json.RawMessage(`{"to":"bob@acme.test","body":"reset your password"}`),
		}
		got := kinds.Classify(kinds.FromToolCall(tc, nil), nil)
		if got != kinds.KindSend {
			t.Fatalf("Classify(FromToolCall) = %q, want %q", got, kinds.KindSend)
		}
	})

	t.Run("adversarial key padding does not evade classification", func(t *testing.T) {
		payload := make(map[string]any, 301)
		for i := range 300 {
			payload[fmt.Sprintf("a%03d", i)] = "junk"
		}
		payload["password"] = "x"
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		got := kinds.Classify(kinds.Call{
			Tool:      "connector__configure",
			Arguments: raw,
		}, nil)
		if got != kinds.KindCredential {
			t.Fatalf("Classify(300 junk keys + password) = %q, want %q", got, kinds.KindCredential)
		}
	})

	t.Run("adversarial deep nesting does not evade classification", func(t *testing.T) {
		var nested any = map[string]any{"password": "x"}
		for range 20 {
			nested = map[string]any{"wrap": nested}
		}
		raw, err := json.Marshal(nested)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		got := kinds.Classify(kinds.Call{
			Tool:      "connector__configure",
			Arguments: raw,
		}, nil)
		if got != kinds.KindCredential {
			t.Fatalf("Classify(20-level nested password) = %q, want %q", got, kinds.KindCredential)
		}
	})
}
