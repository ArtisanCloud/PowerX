package requirements

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func turn(t *testing.T, prior *Intake, text string) *Intake {
	t.Helper()
	r := NewIntake(uuid.New(), uuid.New(), fingerprint(text))
	require.NoError(t, r.CaptureText(text, prior, false))
	return r
}

func TestT007SalesSourceAndRevision(t *testing.T) {
	text := "按近 30 天销量列出我能查看的前 10 件商品"
	r := turn(t, nil, text)
	require.NotNil(t, r.Target)
	require.Equal(t, "商品", text[r.Target.Start:r.Target.End])
	quotes := map[string]string{}
	for _, f := range r.Active {
		require.Equal(t, r.Message, f.Message)
		quotes[f.Kind] = text[f.Start:f.End]
	}
	require.Len(t, r.Active, 4)
	require.Equal(t, map[string]string{"scope": "我能查看的", "window": "近 30 天", "order": "销量", "limit": "前 10 件"}, quotes)
	correction := "可以，改按最近更新时间，先给我看一件"
	update := turn(t, r, correction)
	require.Equal(t, r.Task, update.Task)
	require.EqualValues(t, 2, update.Revision)
	require.Len(t, update.Active, 3)
	require.Len(t, update.Changes, 3)
	require.Len(t, r.Active, 4)
	require.Equal(t, r.Target, update.Target)
	for _, f := range update.Active {
		if f.Kind == "scope" {
			require.Equal(t, r.Message, f.Message)
		} else {
			require.Equal(t, update.Message, f.Message)
			require.Equal(t, map[string]string{"order": "最近更新时间", "limit": "给我看一件"}[f.Kind], correction[f.Start:f.End])
		}
	}
	fresh := turn(t, update, "帮我查一个商品的状态")
	require.NotEqual(t, r.Task, fresh.Task)
	require.Nil(t, fresh.Previous)
}

func TestT007KeepUnresolvedAndBounds(t *testing.T) {
	r := turn(t, nil, "如果合同有效，X-UNKNOWN，X-UNKNOWN，不要发通知")
	require.Equal(t, "optional", turn(t, nil, "可选附带导出").Active[0].Necessity)
	require.Len(t, r.Active, 3)
	require.Equal(t, "condition", r.Active[0].Kind)
	require.Equal(t, "unresolved", r.Active[1].Kind)
	require.True(t, r.Active[2].Negative)
	require.Equal(t, "repeated", r.Changes[0].Reason)
	data, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(data), "X-UNKNOWN")
	unknown := turn(t, r, "取消一个不认识的条件")
	require.Len(t, unknown.Active, 4)
	require.True(t, unknown.Active[3].Negative)
	added := turn(t, r, "补充区域限制")
	undo := turn(t, added, "撤回上一条")
	require.Equal(t, r.Active, undo.Active)
	require.Len(t, undo.Changes, 1)
	for _, text := range []string{" ", string([]byte{0xff}), strings.Repeat("a", 65537), strings.Repeat("a，", 65)} {
		require.ErrorIs(t, NewIntake(uuid.New(), uuid.New(), "").CaptureText(text, nil, false), ErrIntake)
	}
}
