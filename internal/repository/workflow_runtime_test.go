package repository

import (
	"encoding/json"
	"testing"
)

func TestMatchCondition(t *testing.T) {
	tests := []struct {
		name      string
		condition ConditionExpr
		data      map[string]any
		want      bool
	}{
		{name: "nested string equals", condition: ConditionExpr{Path: "$.user.tier", Operator: "==", Value: json.RawMessage(`"gold"`)}, data: map[string]any{"user": map[string]any{"tier": "gold"}}, want: true},
		{name: "not equal uses actual result", condition: ConditionExpr{Path: "count", Operator: "!=", Value: json.RawMessage(`2`)}, data: map[string]any{"count": float64(1)}, want: true},
		{name: "numeric greater than", condition: ConditionExpr{Path: "count", Operator: ">", Value: json.RawMessage(`2`)}, data: map[string]any{"count": float64(3)}, want: true},
		{name: "array membership", condition: ConditionExpr{Path: "state", Operator: "in", Value: json.RawMessage(`["ready","done"]`)}, data: map[string]any{"state": "done"}, want: true},
		{name: "missing path does not equal", condition: ConditionExpr{Path: "missing", Operator: "==", Value: json.RawMessage(`null`)}, data: map[string]any{}, want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := matchCondition(test.condition, test.data)
			if err != nil {
				t.Fatalf("matchCondition() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("matchCondition() = %v, want %v", got, test.want)
			}
		})
	}
}
