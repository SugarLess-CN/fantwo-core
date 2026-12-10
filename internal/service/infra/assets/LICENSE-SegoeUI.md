# 水印主字体（watermark-latin.otf）授权与来源说明

## ⚠️ 请先读这一段

**这个文件是 Microsoft Segoe UI 的子集，Segoe UI 是微软的专有商业字体，
其许可不允许随软件再分发。**

本项目把它 embed 进二进制仅用于**自部署的内部服务**渲染文字水印。
如果你要对外分发这个二进制 / Docker 镜像，或者用于商业发行，**请替换为下面「合规替代」一节的字体**。
替换方式：把新字体放到 `internal/service/infra/assets/watermark-latin.otf`
（只需保证覆盖 ASCII + Latin-1 + 常用符号），重新编译即可，代码无需改动。

## 文件来源

| 项 | 内容 |
|---|---|
| 字体名 | **Segoe UI**（name 表 ID 1 = `Segoe UI`，ID 2 = `Regular`） |
| 原始文件 | 本机 `C:/Windows/Fonts/segoeui.ttf`（Windows 系统预装，随系统许可使用） |
| 版权 | © Microsoft Corporation. All rights reserved. |
| 字符数 | 原字体 3995 字符 → **子集 495 字符** |
| 体积 | 45.7 KB |

## 子集化范围（本项目实际用到的字符）

- ASCII 可打印字符（U+0020–U+007E）：字母、数字、标点
- Latin-1 补充区（U+00A0–U+00FF）：`©` `®` `±` `×` `÷` 等
- 通用标点（U+2000–U+206F）：`—` `–` `…` `‘’“”`
- 类字母符号（U+2100–U+214F）：`™` `℃` `№`
- 箭头（U+2190–U+21FF）

**不含任何中文字形** —— Segoe UI 本身就没有 CJK。

子集化参数：`--layout-features=* --no-hinting --recalc-bounds --drop-tables+=DSIG --name-IDs=*`

## 为什么需要中文字体配合

水印文案可能含中文（如「©仅供内部使用」）。Segoe UI 没有中文字形，
`font.Drawer` 遇到缺字会跳过 → 中文水印会变成空白。

所以绘制时使用 **`fallbackFace`（见 `watermark_face.go`）**：

```
Segoe UI（拉丁/符号，本文件）
  ↓ 缺字时回退
Noto Sans SC（中文，watermark.otf，OFL-1.1）
```

回退是按 **rune** 逐个判断的（`font.Face` 以 rune 取字形），
不能按字节或 glyph index 分 —— 两个字体的 index 空间互不相关。

## 合规替代（推荐用于任何对外分发）

| 字体 | 许可 | 说明 |
|---|---|---|
| **Selawik** | **SIL OFL 1.1** | ✅ **微软官方为 Segoe UI 做的开源度量兼容替代**（[microsoft/Selawik](https://github.com/microsoft/Selawik)）。字形相似但不相同，度量对齐，可直接替换本文件 |
| Noto Sans / Open Sans / Inter | OFL 1.1 | 风格不同，但完全合规 |

替换为 Selawik 时，中文回退部分（`watermark.otf`）无需改动。

## 使用位置

- 编译期 `//go:embed assets/watermark-latin.otf`（见 `internal/service/infra/watermark.go`）
- 仅在服务端为上传图片绘制文字水印时使用，**不通过任何 HTTP 接口对外暴露字体文件**
- 运行期参数（模板 / 形态 / 位置 / 不透明度 / 字号）从 config 表读取，见
  `model.DefaultConfigSeeds()` 的 `upload_watermark_*` 项

## 2026-12-10 更新

改用 **Segoe UI Bold**（`segoeuib.ttf`）子集 —— 用户要求水印为粗体中空字。
许可限制与替换建议（Selawik）同上，不变。
