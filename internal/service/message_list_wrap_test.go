// 「列表包装三字段并存」过渡契约的回归测试（T-42d）。
//
// 背景：私信的三个列表接口历史上把数组放在 data 里（{data,meta} / {data}），
// 与全站另外 53 个分页接口的 {list,meta} 不一致，前端聊天页只能写
// `res.data?.data?.data`（app/chat/[id].tsx:812）。本轮做**非破坏性过渡**：
// 同时给 data 与 list，两者指向同一份数据，旧前端不破、新前端可迁。
//
// 这个测试锁住四条不变量，任何一条破了都说明过渡失败：
//  1. 同一响应里 data 与 list 都存在（不能只有其一）；
//  2. 两者内容完全一致（顺序、元素都相同 —— 必须是同一份切片，不是两份拷贝）；
//  3. 空列表输出 `[]` 不是 `null`（docs/21 §一 数组规则）；
//  4. meta 字段原样保留（不是被顺带改掉的）。
package service

import (
	"encoding/json"
	"reflect"
	"testing"
)

// decodeWrap 把结果体序列化后解成 map，便于按 JSON 键断言（而不是按结构体字段）。
func decodeWrap(t *testing.T, label string, v interface{}) map[string]interface{} {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("%s: json.Marshal 失败: %v", label, err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("%s: json.Unmarshal 失败: %v (%s)", label, err, raw)
	}
	return got
}

// assertDataListSame 断言 data 与 list 并存、内容一致、且不是 null。
func assertDataListSame(t *testing.T, label string, got map[string]interface{}, wantLen int) {
	t.Helper()
	dataV, hasData := got["data"]
	listV, hasList := got["list"]
	if !hasData {
		t.Fatalf("%s: 缺少 data 字段（旧前端会当场空白）", label)
	}
	if !hasList {
		t.Fatalf("%s: 缺少 list 字段（全站统一形态没给出来）", label)
	}
	// 空值必须是 []，不是 null —— nil 切片会被序列化成 null，违反 docs/21
	if dataV == nil || listV == nil {
		t.Fatalf("%s: data/list 不得为 null，实际 data=%#v list=%#v", label, dataV, listV)
	}
	dataArr, ok1 := dataV.([]interface{})
	listArr, ok2 := listV.([]interface{})
	if !ok1 || !ok2 {
		t.Fatalf("%s: data/list 必须是数组，实际 data=%T list=%T", label, dataV, listV)
	}
	if len(dataArr) != wantLen || len(listArr) != wantLen {
		t.Fatalf("%s: 期望各 %d 条，实际 data=%d list=%d", label, wantLen, len(dataArr), len(listArr))
	}
	// 内容与顺序必须完全一致（同一份切片赋给两个字段的直接后果）
	if !reflect.DeepEqual(dataArr, listArr) {
		t.Fatalf("%s: data 与 list 内容不一致\ndata=%v\nlist=%v", label, dataArr, listArr)
	}
}

// TestConversationListVO_DataListCoexist 会话列表非空：data 与 list 并存且同值。
func TestConversationListVO_DataListCoexist(t *testing.T) {
	items := []ConversationVO{
		{ConversationID: "c-1", CounterpartID: "u-a", UnreadCount: 2},
		{ConversationID: "c-2", CounterpartID: "u-b", UnreadCount: 0},
	}
	out := newConversationListVO(items, CursorMeta{Limit: 20, HasMore: true, NextCursor: "cur-1"})
	got := decodeWrap(t, "ConversationListVO", out)

	assertDataListSame(t, "ConversationListVO", got, 2)
	// meta 原样保留
	meta, ok := got["meta"].(map[string]interface{})
	if !ok {
		t.Fatalf("meta 应为对象，实际 %#v", got["meta"])
	}
	if meta["limit"] != float64(20) || meta["has_more"] != true || meta["next_cursor"] != "cur-1" {
		t.Errorf("meta 三项不符：%v", meta)
	}
	// 顺带守住 docs/21：整个响应体不许有 null
	assertNoNull(t, "ConversationListVO", out)
}

// TestConversationListVO_EmptyIsArray 空会话列表：data 与 list 都是 []，不是 null。
func TestConversationListVO_EmptyIsArray(t *testing.T) {
	out := newConversationListVO(nil, CursorMeta{Limit: 20}) // 传 nil 是最坏情况
	got := decodeWrap(t, "ConversationListVO/empty", out)
	assertDataListSame(t, "ConversationListVO/empty", got, 0)
	assertNoNull(t, "ConversationListVO/empty", out)
}

// TestPrivateHistoryVO_DataListCoexist 私信历史：三字段并存同值（含 meta 的游标字段）。
func TestPrivateHistoryVO_DataListCoexist(t *testing.T) {
	items := []PrivateMessageVO{
		{ID: "m-1", ConversationID: "c-1", SenderID: "u-a", ReceiverID: "u-b", MessageKind: "text", Content: "在吗"},
	}
	out := newPrivateHistoryVO(items, CursorMeta{Limit: 20, HasMore: false})
	got := decodeWrap(t, "PrivateHistoryVO", out)
	assertDataListSame(t, "PrivateHistoryVO", got, 1)
	assertNoNull(t, "PrivateHistoryVO", out)

	// 元素里的接口字段名必须是 snake_case 且与 REST 一致（前端按同一套 key 解析）
	first := got["list"].([]interface{})[0].(map[string]interface{})
	for _, k := range []string{"id", "conversation_id", "sender_id", "receiver_id", "message_kind", "content", "is_read", "is_recalled", "created_at"} {
		if _, ok := first[k]; !ok {
			t.Errorf("私信元素缺字段 %s（socket 与 REST 必须同 key）", k)
		}
	}
}

// TestPrivateHistoryVO_EmptyIsArray 空历史（会话不存在）也必须 []。
func TestPrivateHistoryVO_EmptyIsArray(t *testing.T) {
	out := newPrivateHistoryVO(nil, CursorMeta{Limit: 20})
	got := decodeWrap(t, "PrivateHistoryVO/empty", out)
	assertDataListSame(t, "PrivateHistoryVO/empty", got, 0)
	assertNoNull(t, "PrivateHistoryVO/empty", out)
}

// TestBlockedUserListVO_DataListCoexist 拉黑列表无 meta：data 与 list 同样并存。
func TestBlockedUserListVO_DataListCoexist(t *testing.T) {
	items := []BlockedUserVO{{ID: "b-1", Reason: "骚扰"}}
	out := newBlockedUserListVO(items)
	got := decodeWrap(t, "BlockedUserListVO", out)
	assertDataListSame(t, "BlockedUserListVO", got, 1)
	if _, has := got["meta"]; has {
		t.Error("拉黑列表没有 meta，不该凭空出现")
	}
	assertNoNull(t, "BlockedUserListVO", out)
}

// TestBlockedUserListVO_EmptyIsArray 空拉黑列表也必须 []。
func TestBlockedUserListVO_EmptyIsArray(t *testing.T) {
	out := newBlockedUserListVO(nil)
	got := decodeWrap(t, "BlockedUserListVO/empty", out)
	assertDataListSame(t, "BlockedUserListVO/empty", got, 0)
	assertNoNull(t, "BlockedUserListVO/empty", out)
}

// TestListWrap_SameBackingSlice data 与 list 必须是**同一份**数据，不是两次独立组装。
//
// 这条断言与「内容相同」不同：内容相同但各自组装，将来某处只改一份就会漂移。
// 这里改一个元素的字段，两个字段都要跟着变，才能证明是指向同一底层区域。
func TestListWrap_SameBackingSlice(t *testing.T) {
	items := []ConversationVO{{ConversationID: "c-1", UnreadCount: 1}}
	out := newConversationListVO(items, CursorMeta{Limit: 20})

	// 通过 List 改（切片共享底层数组），Data 必须能看到
	out.List[0].UnreadCount = 99
	if out.Data[0].UnreadCount != 99 {
		t.Fatalf("data 与 list 不是同一份数据：list 改为 99 后 data 仍为 %d", out.Data[0].UnreadCount)
	}
	out.Data[0].ConversationID = "c-1-mutated"
	if out.List[0].ConversationID != "c-1-mutated" {
		t.Fatalf("data 与 list 不是同一份数据：data 改名后 list 仍为 %q", out.List[0].ConversationID)
	}
}
