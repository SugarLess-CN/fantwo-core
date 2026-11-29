#!/usr/bin/env python3
"""T-42d 真机验收：私信列表包装三字段并存（{data, list, meta}）。

断言（全部对着**真实 HTTP 响应**，不是对着结构体）：
  ① GET /message/private/conversations          非空：data 与 list 并存、内容一致、meta 三项在
  ② GET /message/private/conversations          空：data 与 list 都是 [] 不是 null
  ③ GET /message/private/conversations/{uid}/messages  非空：同上（游标分页）
  ④ GET /message/private/conversations/{uid}/messages  空：同上
  ⑤ GET /message/private/blocks                 空：data 与 list 并存且都是 []
  ⑥ 全响应无 null（docs/21）
  ⑦ /message 列表仍是 {list, meta}（对照组：本轮没把它改成 {data,...}）

用法：python scripts/verify-t42d.py [base_url]
退出码 0 = 全过。
"""
import json
import sys
import time
import urllib.error
import urllib.request

BASE = (sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:3992").rstrip("/")
API = BASE + "/api/v1"

PASS, FAIL = [], []


def check(name, cond, detail=""):
    (PASS if cond else FAIL).append((name, detail))


def call(method, path, token=None, body=None, device=True):
    """发一个请求，返回 (http_status, parsed_json_or_None, raw_text)。

    device=True 时恒带 Device-Id：注册/登录都要求该头（否则 20016），
    私信接口的鉴权也用它（服务端按 (user_id, device_id) 建会话）。
    """
    url = API + path
    data = None
    headers = {"Accept": "application/json"}
    if device:
        headers["Device-Id"] = "t42d-dev"
    if body is not None:
        data = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            raw = r.read().decode()
            return r.status, json.loads(raw) if raw else None, raw
    except urllib.error.HTTPError as e:
        raw = e.read().decode()
        try:
            return e.code, json.loads(raw) if raw else None, raw
        except json.JSONDecodeError:
            return e.code, None, raw


def register(prefix):
    """注册一个用户，返回 (token, user_id)。昵称必须唯一（idx_user_nickname）。"""
    stamp = str(int(time.time() * 1000))[-9:]
    username = f"{prefix}_{stamp}"
    nickname = f"{prefix.upper()}{stamp}"
    st, js, raw = call("POST", "/user/register",
                       body={"username": username, "nickname": nickname, "password": "Passw0rd!"})
    if st != 200 or not js or js.get("status_code") != 0:
        raise SystemExit(f"注册失败 [{prefix}]: http={st} raw={raw[:300]}")
    d = js.get("data") or {}
    # 注册即登录：token 字段名是 `token`（不是 access_token），与 /user/login 一致
    tok = d.get("token") or d.get("access_token") or ""
    if not tok:
        raise SystemExit(f"注册返回无 token: {list(d.keys())}")
    return tok, d.get("id", "")


def shape(container, label, path):
    """通用断言：容器里 data/list 并存、内容一致、可 null 检查。返回解析后的数组对。"""
    if not isinstance(container, dict):
        check(f"{path} 返回 {label} 是对象", False, f"实际 {type(container).__name__}")
        return None, None
    has_d, has_l = "data" in container, "list" in container
    check(f"{path} {label} 有 data 字段", has_d)
    check(f"{path} {label} 有 list 字段", has_l)
    if not (has_d and has_l):
        return None, None
    dv, lv = container["data"], container["list"]
    check(f"{path} {label} data/list 都不是 null", dv is not None and lv is not None,
          f"data={dv!r} list={lv!r}")
    if not isinstance(dv, list) or not isinstance(lv, list):
        check(f"{path} {label} data/list 都是数组", False,
              f"data={type(dv).__name__} list={type(lv).__name__}")
        return None, None
    check(f"{path} {label} data 与 list 长度一致", len(dv) == len(lv),
          f"{len(dv)} vs {len(lv)}")
    check(f"{path} {label} data 与 list 内容一致", dv == lv,
          f"data={json.dumps(dv, ensure_ascii=False)[:200]} list={json.dumps(lv, ensure_ascii=False)[:200]}")
    return dv, lv


def no_null(raw, label):
    check(f"{label} 响应无 null", ":null" not in raw, raw[:200])


def main():
    print(f"=== T-42d 真机验收 {BASE} ===")
    tok_a, uid_a = register("t42da")
    tok_b, uid_b = register("t42db")
    print(f"  用户 A={uid_a}  用户 B={uid_b}")

    # ---------- ① 空会话列表（A 还没有任何会话）----------
    st, js, raw = call("GET", "/message/private/conversations", tok_a)
    check("空会话列表 http=200", st == 200, f"http={st} {raw[:200]}")
    data = (js or {}).get("data") or {}
    dv, lv = shape(data, "空会话", "/message/private/conversations")
    if dv is not None:
        check("空会话列表 data == []", dv == [], f"实际 {dv!r}")
    check("空会话列表有 meta", "meta" in data, f"keys={list(data.keys())}")
    if "meta" in data:
        m = data["meta"]
        check("空会话列表 meta 有 limit/has_more/next_cursor",
              all(k in m for k in ("limit", "has_more", "next_cursor")), f"meta={m}")
    no_null(raw, "空会话列表")

    # ---------- ② A → B 发一条私信，会话列表变非空 ----------
    st, js, raw = call("POST", f"/message/private/{uid_b}", tok_a,
                       body={"content": "T42d hello", "message_kind": "text"})
    check("发送私信 http=200", st == 200, f"http={st} {raw[:300]}")
    check("发送私信 status_code=0", (js or {}).get("status_code") == 0, raw[:200])
    msg = ((js or {}).get("data") or {})
    for k in ("message_kind", "is_read", "is_recalled", "sender_id", "receiver_id",
              "created_at", "conversation_id"):
        check(f"私信 REST 元素含 {k}", k in msg, f"keys={list(msg.keys())}")

    st, js, raw = call("GET", "/message/private/conversations", tok_a)
    check("非空会话列表 http=200", st == 200, f"http={st}")
    data = (js or {}).get("data") or {}
    dv, lv = shape(data, "非空会话", "/message/private/conversations")
    if dv is not None:
        check("非空会话列表恰好 1 条", len(dv) == 1, f"实际 {len(dv)}")
        item = dv[0]
        for k in ("conversation_id", "counterpart_id", "unread_count"):
            check(f"会话项含 {k}", k in item, f"keys={list(item.keys())}")
        check("会话项 counterpart_id == 对方 uid", item.get("counterpart_id") == uid_b,
              f"{item.get('counterpart_id')} vs {uid_b}")
        check("会话项含 latest_message", "latest_message" in item, f"keys={list(item.keys())}")
        lm = item.get("latest_message") or {}
        for k in ("message_kind", "is_read", "is_recalled", "sender_id", "receiver_id", "created_at", "conversation_id"):
            check(f"latest_message 含 {k}", k in lm, f"keys={list(lm.keys())}")
    no_null(raw, "非空会话列表")

    # ---------- ③ 私信历史（非空）----------
    st, js, raw = call("GET", f"/message/private/conversations/{uid_b}/messages", tok_a)
    check("非空私信历史 http=200", st == 200, f"http={st}")
    data = (js or {}).get("data") or {}
    dv, lv = shape(data, "非空历史", "/message/private/conversations/{uid}/messages")
    if dv is not None:
        check("非空私信历史恰好 1 条", len(dv) == 1, f"实际 {len(dv)}")
        check("历史元素 content 正确", dv[0].get("content") == "T42d hello",
              f"实际 {dv[0].get('content')!r}")
    check("非空私信历史有 meta", "meta" in data, f"keys={list(data.keys())}")
    no_null(raw, "非空私信历史")

    # ---------- ④ 私信历史（空：B 还没跟 A 聊过反向；用一个不存在的会话对象）----------
    tok_c, uid_c = register("t42dc")
    st, js, raw = call("GET", f"/message/private/conversations/{uid_b}/messages", tok_c)
    check("空私信历史 http=200", st == 200, f"http={st}")
    data = (js or {}).get("data") or {}
    dv, lv = shape(data, "空历史", "/message/private/conversations/{uid}/messages")
    if dv is not None:
        check("空私信历史 data == []", dv == [], f"实际 {dv!r}")
    no_null(raw, "空私信历史")

    # ---------- ⑤ 拉黑列表（无 meta，直出数组）----------
    st, js, raw = call("GET", "/message/private/blocks", tok_a)
    check("拉黑列表 http=200", st == 200, f"http={st}")
    data = (js or {}).get("data") or {}
    dv, lv = shape(data, "空拉黑", "/message/private/blocks")
    if dv is not None:
        check("空拉黑列表 data == []", dv == [], f"实际 {dv!r}")
    check("拉黑列表不带 meta", "meta" not in data, f"keys={list(data.keys())}")
    no_null(raw, "空拉黑列表")

    # 拉黑一个人 → 列表变非空，再验一遍并存
    st, js, raw = call("POST", f"/message/private/block/{uid_b}", tok_a, body={"reason": "T42d 测试"})
    check("拉黑 http=200", st == 200, f"http={st} {raw[:200]}")
    st, js, raw = call("GET", "/message/private/blocks", tok_a)
    data = (js or {}).get("data") or {}
    dv, lv = shape(data, "非空拉黑", "/message/private/blocks")
    if dv is not None:
        check("非空拉黑列表恰好 1 条", len(dv) == 1, f"实际 {len(dv)}")
        # 注意：拉黑项的 id 是 user_block 记录的主键，被拉黑者 id 在 blocked_user.id
        bu = dv[0].get("blocked_user") or {}
        check("拉黑项 blocked_user.id 是被拉黑者", bu.get("id") == uid_b,
              f"id={dv[0].get('id')} blocked_user={bu}")
    no_null(raw, "非空拉黑列表")

    # ---------- ⑥ 对照组：/message 仍是 {list, meta}（没被误改）----------
    st, js, raw = call("GET", "/message", tok_a)
    check("/message http=200", st == 200, f"http={st}")
    data = (js or {}).get("data") or {}
    check("/message 仍是 {list, meta}", "list" in data and "meta" in data,
          f"keys={list(data.keys())}")
    check("/message 未被加上 data 字段（避免与私信包装混淆）", "data" not in data,
          f"keys={list(data.keys())}")

    # ---------- 输出 ----------
    for n, _ in PASS:
        print(f"  ✓ {n}")
    for n, d in FAIL:
        print(f"  ✗ {n}  {d}")
    print(f"\n{len(PASS)} 通过 / {len(FAIL)} 未通过")
    return 1 if FAIL else 0


if __name__ == "__main__":
    sys.exit(main())
