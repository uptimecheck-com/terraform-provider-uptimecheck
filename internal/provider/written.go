package provider

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The API stores some values in its own form: https://example.com becomes https://example.com/, texts are
// trimmed, passwords come back empty. Terraform needs the value as written in the configuration, so the
// state keeps that, and the API's last answer is remembered next to it (in private state). While the API
// keeps giving the same answer, nothing has changed; another answer is drift and goes into the state.

// answerKey is where the API's last answer is kept in a resource's private state.
const answerKey = "answer"

type privateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type privateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// namedAnswer is what is remembered of a project or alert channel: the API trims its name.
type namedAnswer struct {
	Name *string `json:"name"`
}

// lastAnswer reads the remembered answer. It stays empty for an imported resource and for state written
// by versions before 0.2.2, where the state holds the API's own values.
func lastAnswer(ctx context.Context, private privateReader, into any) diag.Diagnostics {
	raw, diags := private.GetKey(ctx, answerKey)
	if diags.HasError() || len(raw) == 0 {
		return diags
	}
	if err := json.Unmarshal(raw, into); err != nil {
		diags.AddError("Couldn't read the private state", err.Error())
	}
	return diags
}

func rememberAnswer(ctx context.Context, private privateWriter, answer any) diag.Diagnostics {
	raw, err := json.Marshal(answer)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Couldn't save the API's answer", err.Error())
		return diags
	}
	return private.SetKey(ctx, answerKey, raw)
}

// asWritten is the value for the state: `mine` (from the plan or the state) while the API's answer is the
// one it gave for it (`last`, nil when unknown), else what the API says now. A blank text and none at all
// are the same to the API.
func asWritten(mine types.String, now, last *string) types.String {
	if mine.IsUnknown() {
		return stringOrNull(now)
	}
	if now == nil || *now == "" {
		if strings.TrimSpace(mine.ValueString()) == "" {
			return mine
		}
		return types.StringNull()
	}
	if !mine.IsNull() && last != nil && *now == *last {
		return mine
	}
	return types.StringValue(*now)
}
