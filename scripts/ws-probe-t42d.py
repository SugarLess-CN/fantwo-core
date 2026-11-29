#!/usr/bin/env python3
"""T-42d WS 事件实证：真机连 /api/v1/ws-message，抓真实下发帧，打印字段清单。

为什么必须跑这个而不是「按 REST 反推」：
socket 载荷是 service 层直接塞 VO 推出来的，与 REST 的 **dto 是同一套结构体**
（`dto.PrivateMessageDto` / `dto.ConversationDto` / `dto.UnreadCountDto`），
但**这个结论要实测证明**——前端聊天页按 camelCase 解析就会静默取不到值，
所以字段名必须在真实帧上逐字核对，不能凭"应该一致"下结论。

抓取场景（覆盖任务书要求的全部事件）：
  ① connect                         → connected
  ② A→B sendMessage（私信）          → privateMessage ×2（双方各一帧）、
                                       newMessage ×2、privateConversationUpdated ×2、unreadCount
  ③ B getPrivateConversations        → privateConversations（{data,list,meta} 与 REST 同构）
  ④ B getPrivateHistory              → privateHistory
  ⑤ B readPrivateConversation        → privateMessagesReadReceipt（推给 A）、privateConversationRead
  ⑥ pending                          → 若干

用法：python scripts/ws-probe-t42d.py [base_url]
输出：每个事件名一帧真实 JSON（截断展示）+ 字段名清单，可直接贴进 docs/32。
"""
import asyncio
import json
import sys
import time
import urllib.error
import urllib.request

BASE = (sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:3992").rstrip("/")
API = BASE + "/api/v1"
WS = BASE.replace("http://", "ws://").replace("https://", "wss://") + "/api/v1/ws-message"

DEV = "t42d-ws"


def call(method, path, token=None, body=None):
    headers = {"Accept": "application/json", "Device-Id": DEV}
    data = None
    if body is not None:
        data = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(API + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            return json.loads(r.read().decode())
    except urllib.error.HTTPError as e:
        raise SystemExit(f"{method} {path} -> HTTP {e.code}: {e.read().decode()[:300]}")


def register(prefix):
    stamp = str(int(time.time() * 1000))[-9:]
    js = call("POST", "/user/register", body={
        "username": f"{prefix}_{stamp}",
        "nickname": f"{prefix.upper()}{stamp}",
        "password": "Passw0rd!",
    })
    d = js["data"]
    return d["token"], d["id"]


class Probe:
    """收帧器：连上后持续把收到的帧按 (event, 第几次) 存下来。"""

    def __init__(self, name, token):
        self.name, self.token = name, token
        self.frames = []          # [(event, data)]
        self._task = None
        self._ws = None
        self._stop = False

    async def run(self):
        import websockets
        try:
            async with websockets.connect(f"{WS}?token={self.token}", max_size=None) as ws:
                self._ws = ws
                while not self._stop:
                    try:
                        raw = await asyncio.wait_for(ws.recv(), timeout=0.4)
                    except asyncio.TimeoutError:
                        continue
                    except Exception:
                        break
                    try:
                        f = json.loads(raw)
                    except json.JSONDecodeError:
                        continue
                    self.frames.append((f.get("event", ""), f.get("data")))
        except Exception as e:  # noqa: BLE001
            print(f"  ! {self.name} WS 错误: {e}")

    async def send(self, event, data=None):
        await self._ws.send(json.dumps({"event": event, "data": data}))

    def take(self, event):
        """取并消费该事件的下一帧（避免重复统计）。"""
        for i, (e, d) in enumerate(self.frames):
            if e == event:
                self.frames.pop(i)
                return d
        return None

    def seen(self):
        return sorted({e for e, _ in self.frames})


def keys_of(v):
    if isinstance(v, dict):
        return list(v.keys())
    return []


async def main():
    print(f"=== T-42d WS 实证 {WS} ===")
    tok_a, uid_a = register("t42wsA")
    tok_b, uid_b = register("t42wsB")
    print(f"  A={uid_a}\n  B={uid_b}")

    pa = Probe("A", tok_a)
    pb = Probe("B", tok_b)
    ta = asyncio.create_task(pa.run())
    tb = asyncio.create_task(pb.run())
    await asyncio.sleep(1.2)   # 等 connected 帧

    def dump(event, data, note=""):
        # 先给一份「字段清单」摘要（人读），再给完整紧凑 JSON（机器读、可贴文档）。
        # 不能对 JSON 做定长截断：一旦截断，后面的字段（meta / list）就看不见了，
        # 「字段是否真的存在」这种断言会变成假证据。
        print(f"\n--- {event} {note} ---")
        if isinstance(data, dict):
            print("FIELD_NAMES:", json.dumps(list(data.keys()), ensure_ascii=False))
            for k in ("data", "list"):
                v = data.get(k)
                if isinstance(v, list):
                    item_keys = list(v[0].keys()) if v and isinstance(v[0], dict) else []
                    print(f"FIELD_NAMES.{k}[0]:", json.dumps(item_keys, ensure_ascii=False))
                    print(f"LEN.{k}: {len(v)}")
            if isinstance(data.get("meta"), dict):
                print("FIELD_NAMES.meta:", json.dumps(list(data["meta"].keys()), ensure_ascii=False))
        print("FULL:", json.dumps(data, ensure_ascii=False))

    # ① connected
    for p in (pa, pb):
        d = p.take("connected")
        if d is not None:
            dump("connected", d, f"({p.name})")

    # ② A → B 发私信（走 WS sendMessage，服务端会同时推 REST 那套 VO）
    await pa.send("sendMessage", {
        "to_user_id": uid_b, "content": "T42d WS 实证消息",
        "message_kind": "text", "type": "private",
    })
    await asyncio.sleep(1.5)

    got = {}
    for p in (pa, pb):
        for ev in ("privateMessage", "newMessage", "privateConversationUpdated"):
            d = p.take(ev)
            if d is not None and ev not in got:
                got[ev] = d
                dump(ev, d, f"(to {p.name})")
    d = pb.take("unreadCount")
    if d is not None:
        got["unreadCount"] = d
        dump("unreadCount", d, "(to B)")

    # ③ B 拉会话列表（WS 版）
    await pb.send("getPrivateConversations", {"limit": 20})
    await asyncio.sleep(0.9)
    d = pb.take("privateConversations")
    if d is not None:
        dump("privateConversations", d, "(to B)")

    # ④ B 拉私信历史（读后自动已读 → 会推回执）
    await pb.send("getPrivateHistory", {"user_id": uid_a, "limit": 20})
    await asyncio.sleep(1.2)
    d = pb.take("privateHistory")
    if d is not None:
        dump("privateHistory", d, "(to B)")

    # ⑤ 回执推到 A
    for ev in ("privateMessagesReadReceipt", "privateConversationRead"):
        for p, nm in ((pa, "A"), (pb, "B")):
            d = p.take(ev)
            if d is not None:
                dump(ev, d, f"(to {nm})")
                break

    # ⑥ 未读计数 / 单条已读 / 撤回 —— 补齐事件表
    await pb.send("getUnreadCount")
    await asyncio.sleep(0.6)
    d = pb.take("unreadCount")
    if d is not None:
        dump("unreadCount", d, "(getUnreadCount 应答)")

    await pb.send("markAllAsRead", {"type": ""})
    await asyncio.sleep(0.8)
    d = pb.take("allMarkedAsRead")
    if d is not None:
        dump("allMarkedAsRead", d, "(to B)")

    # ⑦ 撤回真实存在的消息 → privateMessageRecalled（用上一步抓到的 id）
    recalled_id = got.get("privateMessage", {}).get("id", "")
    if recalled_id:
        await pa.send("recallPrivateMessage", {"message_id": recalled_id, "reason": "T42d 撤回实证"})
        await asyncio.sleep(1.2)
        for p, nm in ((pa, "A"), (pb, "B")):
            d = p.take("privateMessageRecalled")
            if d is not None:
                dump("privateMessageRecalled", d, f"(to {nm})")
                break

    # ⑧ 单条已读 readMessage → read 帧
    await pb.send("readMessage", {"message_id": recalled_id or "x"})
    await asyncio.sleep(0.7)
    d = pb.take("read")
    if d is not None:
        dump("read", d, "(to B)")

    # ⑨ 站内消息历史 getHistory → history
    await pb.send("getHistory", {"page": 1, "limit": 5})
    await asyncio.sleep(0.9)
    d = pb.take("history")
    if d is not None:
        dump("history", d, "(to B)")

    # ⑩ 批量操作 batchOperation → batchOperationResult
    await pb.send("batchOperation", {"message_ids": ["none"], "action": "read"})
    await asyncio.sleep(0.8)
    d = pb.take("batchOperationResult")
    if d is not None:
        dump("batchOperationResult", d, "(to B)")

    # ⑪ 连接类：ping / join / leave / getProfile / subscribeUserStatus / getUserStatus
    await pb.send("ping")
    await asyncio.sleep(0.5)
    d = pb.take("pong")
    if d is not None:
        dump("pong", d, "(to B)")

    await pb.send("join")
    await asyncio.sleep(0.4)
    d = pb.take("joined")
    if d is not None:
        dump("joined", d, "(to B)")

    await pb.send("getProfile")
    await asyncio.sleep(0.4)
    d = pb.take("profile")
    if d is not None:
        dump("profile", d, "(to B)")

    await pb.send("subscribeUserStatus", {"user_id": uid_a})
    await asyncio.sleep(0.5)
    d = pb.take("userStatus")
    if d is not None:
        dump("userStatus", d, "(to B)")

    await pb.send("leave")
    await asyncio.sleep(0.4)
    d = pb.take("leaved")
    if d is not None:
        dump("leaved", d, "(to B)")

    pa._stop = True
    pb._stop = True
    await asyncio.sleep(0.5)
    ta.cancel()
    tb.cancel()

    print("\n=== 未消费帧的事件名 ===")
    print(" A:", pa.seen() or "（无）")
    print(" B:", pb.seen() or "（无）")
    return 0


if __name__ == "__main__":
    sys.exit(asyncio.run(main()))
