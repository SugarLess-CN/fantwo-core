// Package ws —— socket.io Redis adapter 的 JSON parser（2026-12-02 多实例）。
//
// 为什么需要它（实测踩坑）：
// zishang520/socket.io 的 Redis adapter 默认用 **msgpack** 做跨实例编码
// （utils.MsgPack()）。vmihailenco/msgpack 默认读 `msgpack:"..."` tag，没有则
// 回退 **Go 字段名**。库只给自己的内部结构（Handshake / RedisPacket）写了 msgpack tag，
// 业务载荷（dto.PrivateMessageDto 等）只有 json tag → 跨实例转发后字段名变成
// ID / ConversationID / SenderID（PascalCase），客户端拿到的 snake_case 契约被破坏。
//
// 同实例不走 adapter（直接 Emit），所以是 snake_case；一上多实例就坏 —— 极隐蔽。
//
// 修法：adapter 的 Parser 是可替换的简单接口（Encode/Decode），换成 encoding/json。
// json.Marshal 遵守 json tag，业务载荷跨实例后仍是 snake_case。
// RedisPacket 的内部结构同时带 json + msgpack tag，JSON 编码同样正确。
package ws

import "encoding/json"

// jsonParser 用 encoding/json 做 Redis 跨实例编码（遵守 json tag）。
type jsonParser struct{}

// Encode 序列化。
func (jsonParser) Encode(v any) ([]byte, error) { return json.Marshal(v) }

// Decode 反序列化。
func (jsonParser) Decode(b []byte, v any) error { return json.Unmarshal(b, v) }
