# F-021 · 转换器丢弃 `@Description`，全站接口说明在 Apifox/前端 spec 里恒为空

| 项 | 内容 |
|---|---|
| **发现时间** | 2026-12-10 |
| **触发** | 用户要求「在 apifox 和代码中写清楚，默认是打全图水印的」 |
| **影响面** | **全站 22 个写了 `@Description` 的操作**，说明在 `openapi.json` / `exports/openapi.json` / Apifox 全部为空 |
| **严重级别** | P2 —— 不影响功能，但文档承诺的关键行为（如「默认满屏水印」）传达不到前端 |
| **根因** | `swagger2_to_oas3()` 构造 `nop` 时只搬 `summary`/`operationId`/`tags`/`responses`，**漏了 `description`** |
| **状态** | ✅ 代码与本地三份产物已修；⚠️ Apifox 侧受工具限制需界面删条目重导（见 §五） |

---

## 一、现象

给 `/upload/file` 等接口加了 `@Description` 说明「默认满屏水印」，
`make swag` 后 `docs/swagger/swagger.json` 里**有完整内容**：

```json
"description": "⚠️ **默认行为：服务端自动叠加全屏平铺水印**，客户端无需也无法通过参数关闭。\n本接口**不接受水印参数**..."
```

但跑 `gen-openapi.py` 后，`openapi.json` 里同一操作：

```json
"description": ""
```

**有 description 的操作数：0**（应为 22）。

## 二、复现步骤

```bash
# 1. 给任意 handler 加 @Description
# 2. 生成
python scripts/gen-openapi.py
# 3. 对照
python - <<'EOF'
import json
sw=json.load(open('docs/swagger/swagger.json',encoding='utf-8'))
o3=json.load(open('openapi.json',encoding='utf-8'))
print('swag 有:', bool(sw['paths']['/upload/file']['post'].get('description')))
print('OAS3 有:', bool(o3['paths']['/upload/file']['post'].get('description')))
EOF
# 期望 True/True，实际 True/False
```

## 三、根因

`scripts/gen-apifox-enhanced.py::swagger2_to_oas3` 第 669 行：

```python
nop = {"summary": op.get("summary", ""),
       "operationId": op.get("operationId", ...),
       "tags": op.get("tags", []),
       "responses": {...}}
# ← description 从未被搬运
```

**为什么 `enhance_op` 的兜底没救回来**：它用的是
`op.setdefault('description', '')` —— 键不存在才设值。
但这里 `nop` 压根没这个键，`setdefault` 补的是**空串**，
等于「补齐了一个空描述」，看起来处理过了，实际内容早丢了。

同理 `deprecated` 也没搬（swagger2 的弃用标记同样丢失）。

## 四、修复

```python
nop = {"summary": op.get("summary", ""),
       # description 必须搬运（2026-12-10 修）
       "description": op.get("description", ""),
       "operationId": ...,
       "tags": ...,
       "responses": ...}
if op.get("deprecated"):
    nop["deprecated"] = True
```

### 4.1 顺带把水印默认行为写进三层文档

| 层 | 内容 |
|---|---|
| **DTO**（`UploadWatermarkDto`） | 顶部加「⚠️ 默认行为：所有图片一律打全屏平铺水印」+ **四行对照表**（想要什么效果 → 必须显式设什么）；明确「这些字段是服务端配置的只读快照，不是上传入参」 |
| **配置键注释 + 种子描述** | `upload_watermark_type` 标注「默认 1，不配置即满屏」；`location` 标注「只改此项不会关闭满屏水印」；`enabled` 标注「要完全不打必须显式 false」 |
| **handler `@Description`** | `/upload/config`、`/upload/file`、`/upload/avatar`、`/upload/presign`、`/upload/confirm` 五个入口 |

### 4.2 查清并写明一个此前没文档化的事实

**S3 直传路径（presign + confirm）不加水印** ——
文件由客户端直接 PUT 到 S3，服务端只发签名与建记录，
`ConfirmUpload` 里没有任何 `processImage`/watermark 调用（grep 验证）。

这意味着 `watermark.enabled` / `type` 对直传链路**完全无效**。
需要强制水印的场景必须走 `POST /upload/file`。已写进两个接口的 `@Description`。

### 4.3 否掉的备选

| 方案 | 为什么否掉 |
|---|---|
| 在 `enhance_op` 里改成强制覆盖 description | 那是增强层，源数据已在上一层丢失，覆盖也拿不回来 |
| 只改 Apifox 界面手工填说明 | 治标。下次重新生成 spec 又丢，且前端读的 `openapi.json` 仍空 |
| 把说明塞进 summary | summary 是短标题，长文放进去界面显示会截断 |

## 五、验证

### 5.1 修复前后对照

```
修复前：有 description 的操作数 0
修复后：有 description 的操作数 22

GET  /upload/config  → "返回服务端当前生效的上传与水印配置（只读快照，不是上传入参）..."
POST /upload/file    → "⚠️ 默认行为：服务端自动叠加全屏平铺水印，客户端无需也无法通过参数关闭..."
POST /upload/presign → "⚠️ 直传路径绕过服务端图像处理，不会叠加水印..."
```

### 5.2 新增 3 条验收断言（`verify-t42.py`）

- **`@Description` 未丢失** —— 对照 swag 原始产物，源里有 description 的操作转换后必须也有
- **水印 type 说明含「默认」与「全屏平铺」**
- **上传接口说明写明默认满屏水印**

```
32 通过 / 0 未通过   （原 29 + 新 3）
```

### 5.3 反向验证

把 `"description": op.get("description", "")` 这行删掉重新生成：

```
✗ @Description 未丢失  丢了 22 个: ['GET /article', 'POST /article', 'POST /comment']
✗ 上传接口说明写明默认满屏水印  实际: 
30 通过 / 2 未通过
```

还原后回到 32/0。

### 5.4 ⚠️ Apifox 侧未生效（工具限制，如实记录）

导入日志 `ep:+0 ~25, schema:+0 ~1`，看似成功，但 **MCP 反查证实内容没变**：

```json
// Apifox 侧 /upload/file
"summary": "上传文件",          ← 旧值（本地已改成「上传文件（默认自动打满屏水印）」）
"description": "",              ← 仍为空

// Apifox 侧 dto.UploadWatermarkDto.type
"description": "Type 水印形态（2026-12-02）：1=全屏平铺（斜向铺满），2=单点定位。"
"examples": [2]                 ← 旧值（本地已是 1 且带「默认」说明）
```

这正是 **AGENTS「Apifox 导入铁律②」** 记录的现象：
导入只增量创建与加字段，**不改已有 description/example/summary**。
官方四个枚举都不提供「按 spec 精确覆盖」；`deleteUnmatchedResources` 删的是整个接口，本项目禁用。

**唯一解法**（铁律已写明）：**在 Apifox 界面删掉这些条目，再跑导入** ——
作为「新增」重建即可带上全部说明。需要删的清单：

- 接口：`/upload/config`、`/upload/file`、`/upload/avatar`、`/upload/presign`、`/upload/confirm`
  （以及其余 17 个有 `@Description` 的操作，若也要同步说明）
- 数据模型：`dto.UploadWatermarkDto`

**不要调导入参数浪费轮次** —— 本项目已实测过所有枚举组合无效。

### 5.5 质量门

```
gofmt -l internal/     空
go build ./...         无输出
go vet ./...           零输出
go test ./... -count=1 19 包全绿
verify-t42.py          32 通过 / 0 未通过
verify-apifox-rules.py 3 份产物合格
```

## 六、影响与风险

### 6.1 行为变化

**无运行时行为变化** —— 纯文档修复。水印的实际默认行为（满屏平铺）在 T-50 已实现，
本次只是把它**写清楚**，让前端与管理端能看到。

### 6.2 遗留

1. **Apifox 侧需界面删条目重导**（见 §5.4），代码与本地产物已正确。
2. **`enhance_op` 的 `setdefault` 模式仍有同类风险**：
   它对 `summary`/`operationId`/`tags`/`deprecated` 也用 setdefault，
   若将来 `swagger2_to_oas3` 又漏搬某个字段，同样会静默补空而不报错。
   已加的 `@Description` 断言只覆盖 description 一项，其余字段暂无守卫。
3. **S3 直传不加水印是设计现状**，不是本次引入。
   若产品要求「所有上传都必须有水印」，需要在 `ConfirmUpload` 里补服务端拉取+处理，
   或干脆禁用直传入口 —— 属独立需求，本轮未动。
