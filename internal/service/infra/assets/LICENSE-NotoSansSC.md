# 水印字体授权说明（watermark.otf）

## 字体来源

- **字体名**：Noto Sans SC（思源/Noto 系列简体中文黑体）
- **原始文件**：`NotoSansSC-VF.ttf`（系统安装的可变字体版本，来源本机 `C:/Windows/Fonts/NotoSansSC-VF.ttf`）
- **上游项目**：Google Noto Fonts / Adobe Source Han Sans（同源设计）
- **版权声明（原文，取自字体 name 表 ID 0）**：
  > © 2014-2020 Adobe (http://www.adobe.com/).
- **许可**：**SIL Open Font License, Version 1.1**（OFL-1.1）
  - 许可全文：https://scripts.sil.org/OFL
  - 字体 name 表 ID 13 原文：*This Font Software is licensed under the SIL Open Font License, Version 1.1. This Font Software is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.*
  - 字体 name 表 ID 14：http://scripts.sil.org/OFL

## 本项目对字体做的处理（OFL §1 允许的修改与再分发）

- **子集化（subsetting）**：用 fontTools `pyftsubset` 从原字体抽取本项目实际需要的字符集，
  文件体积 → **3.9 MB**（补入符号区后由 1.6 MB 增长）。保留字符范围：
  - ASCII 可打印字符（U+0020–U+007E）
  - **Latin-1 补充区（U+00A0–U+00FF）** —— 含 `©` `®` `±` `×` `÷` 等
  - 通用标点（U+2000–U+206F）、类字母符号（U+2100–U+214F，含 `™`）、箭头（U+2190–U+21FF）
  - 中文标点（U+3000–U+303F）与 GB2312 全角符号区
  - GB2312 一级 + 二级全部汉字（6763 字）
  - 合计 **7948 个字符**（2026-12-02 补入 Latin-1 与符号区 —— 原 6891 字符的子集
    缺 `©` `®` `™`，而水印模板常用 `©仅供内部使用` 这类文案，© 会直接不渲染）
- 子集化参数：`--layout-features=*`、`--no-hinting`、`--desubroutinize`、`--recalc-bounds`、丢弃 DSIG 表
- **未修改**：字形轮廓设计、字体名称（family/subfamily 保留 `Noto Sans SC` / `Regular`）、`name` 表中的版权行与许可声明（OFL 要求的版权声明原样保留）

## OFL-1.1 合规要点（与本项目相关的部分）

1. **允许**在软件中嵌入、打包、再分发字体（含子集），无需支付费用；
2. **必须**随字体一起保留上述版权声明与本许可声明（即本文件）；
3. **允许**对字体做修改（子集化即修改），但修改后的字体**不得**使用 Reserved Font Name
   ——Noto Sans SC 未声明 Reserved Font Name，故子集文件沿用原名是允许的；
4. **禁止**单独售卖字体文件本身（本项目是随服务端程序一起分发，属于允许情形）；
5. 字体按「AS IS」提供，无任何担保。

## 使用位置

- 编译期通过 `//go:embed assets/watermark.otf` 嵌入到 `internal/service/infra`
  （见 `watermark.go`），仅在服务端为上传图片绘制文字水印时使用，不对外暴露字体文件。
- 运行时从 config 表读取水印参数（模板 / 位置 / 透明度 / 字号），见
  `model.DefaultConfigSeeds()` 中的 `upload_watermark_*` 项。

## 2026-12-10 变更：改用微软雅黑粗体

用户要求水印为**粗体 + 中空轮廓**，故 `watermark.otf` 已从 Noto Sans SC
换成 **Microsoft YaHei Bold**（`C:\Windows\Fonts\msyhbd.ttc` 的第 0 个 face）子集。

⚠️ **微软雅黑是微软专有字体，不可再分发**。本文件仅用于本地测试服务器渲染。
对外发布前应替换为可自由分发的粗体中文字体，推荐：
- **Noto Sans SC Bold**（OFL-1.1，与原字体同族，只需换 Bold 字重）
- **Source Han Sans SC Bold**（OFL-1.1，思源黑体）

替换方式：用 fontTools 按相同字符集重新抽子集覆盖 `watermark.otf`，**代码无需改动**。

---

## 2026-12-10 定稿：小赖字体 Kosefont（OFL-1.1，可自由分发）

用户从三个候选里选定 **小赖字体**（圆润手写风，最「萌」）：

| 候选 | 观感 | 许可 | 结论 |
|---|---|---|---|
| 汉仪文黑 85W（原神） | 方正硬朗，游戏 UI 感 | ⚠️ 商业，仅个人非商用 | 否掉 |
| 得意黑 Smiley Sans | 倾斜几何，偏「潮」 | ✅ OFL-1.1 | 备选 |
| **小赖字体 Kosefont** | **圆润手写，最萌** | ✅ **OFL-1.1** | ✅ **采用** |

- 上游：https://github.com/lxgw/kose-font （v3.126，★2406）
- 文件：`TTF (Japanese)/Kosefont-JP.ttf`（25 MB 全量）
- 本地子集：按原有 7639 字符集抽取 → **3.1 MB**，含 © 与全部常用中文
- 许可：**SIL Open Font License 1.1**，可自由使用/嵌入/再分发（含商用）
- 派生关系：小赖 ← 濑户字体（SetoFont，OFL）← 同为 OFL 链，无传染问题

**替换方式**（若日后要换）：用 fontTools 按相同字符集重抽子集覆盖 `watermark.otf`，
代码零改动。命令见本文件上方历史条目。

⚠️ 拉丁主字体 `watermark-latin.otf` 仍是 **Segoe UI Bold**（微软专有）——
对外发布前需换成 Selawik Semibold 或思源黑体拉丁部分。

---

## 2026-12-10 最终定稿：猫啃什锦黑 MaokenAssortedSans（OFL-1.1）

用户从 **14 款候选**（100font 圆体标签页筛选 + GitHub 补充）中选定 **猫啃什锦黑**。

### 为什么是它

| 维度 | 结论 |
|---|---|
| **字符覆盖** | 全量 **31220** 字符，目标集 **7639/7639 零缺字**（含 © ®） |
| 观感 | 粗黑饱满，中空轮廓后边框辨识度高于细笔画字体 |
| 许可 | **OFL-1.1**，可自由使用/嵌入/再分发（含商用） |
| 体积 | 子集后 **2.59 MB**（小赖 3.1MB / 站酷 1.4MB） |

对比落选的关键原因：日系可爱体（Hachi Maru Pop / Mochiy Pop / Yusei Magic /
RocknRoll / Klee One）虽萌，但按日文汉字集制作，**简体中文只覆盖 12-13/17**，
「极」「爱」等字形缺失会显示方框 —— 用户昵称是简体中文，不能掉字。

### ⚠️ Reserved Font Name 合规处理

上游 OFL 声明保留名 **"Assorted" / "什锦"**。OFL §3 要求衍生版本不得沿用保留名，
故子集化后已改名（fontTools 改写 name 表 ID 1/3/4/6/16/18）：

```
Family:     Fantwo Watermark CJK
Full name:  Fantwo Watermark CJK Regular
PostScript: FantwoWatermarkCJK-Regular
```

**这是 OFL 合规的必要步骤，不是可选美化** —— 若日后重抽子集，必须同样改名。
OFL 全文见同目录 `LICENSE-OFL-Maoken.txt`。

- 上游：https://github.com/maoken-fonts/MaokenAssortedSans （★213）
- 作者：ZERO子 / Umihotaru
- 原始文件：`font/MaokenAssortedSans.ttf`（12.6 MB）

### 替换方式

用 fontTools 按相同字符集重抽子集覆盖 `watermark.otf`，**代码零改动**；
若换的是带 Reserved Font Name 的字体，记得一并改 name 表。

---

## 2026-12-10 收尾：拉丁也统一到猫啃什锦黑（单字体方案）

用户「拉丁字体也用猫啃什锦黑」。至此**水印只有一个字体文件**。

### 改前 → 改后

| 项 | 改前 | 改后 |
|---|---|---|
| 字体文件 | `watermark.otf`（中文）+ `watermark-latin.otf`（Segoe UI Bold） | **只有 `watermark.otf`** |
| 加载 | `loadWatermarkFonts()` 返回两个 font | `loadWatermarkFont()` 返回一个 |
| 字体面 | `fallbackFace{lf, cf}` 双 face 逐字查找 | 单个 `opentype.Face` |
| 许可风险 | ⚠️ Segoe UI 微软专有，不可再分发 | ✅ **全 OFL-1.1，无任何专有依赖** |
| 中英风格 | 拉丁细而规整、中文粗，混排不协调 | **同一套字形，粗细一致** |

### 删除的文件

- `assets/watermark-latin.otf`（Segoe UI Bold 子集）
- `assets/LICENSE-SegoeUI.md`
- `watermark_face.go`（`fallbackFace` 多字体回退实现，约 130 行，已无实例化）

### 覆盖核验

猫啃什锦黑的拉丁 + 符号覆盖 **96/97**（仅缺 ™，水印文案不用），
中文目标集 **7639/7639 零缺字**。字形均有实际轮廓（非空 glyph）。

### 回归测试改造

`wm_face_test.go` 原本断言 `face.(*fallbackFace)` 类型 + 双字体分工，
现改为**逐字符查 `GlyphIndex`**：

- `TestWatermarkFaceCoverage` —— 中英符号混排串逐字必须有字形（防静默丢字，© 曾丢过一次）
- `TestWatermarkFontIsUnified` —— 同一个 font 必须同时给出中文与拉丁字形
  （若有人改回双字体或换成偏科字体，此断言失败）

比原来的类型断言更直接，也不依赖内部实现形态。

### 真机

中英混排文案 `©故障极其人 PicArt 2026` 满屏平铺，
深底预览确认中英文笔画粗细一致、© 正常渲染。19 包全绿。
