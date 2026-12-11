#!/usr/bin/env python3
"""根 openapi.json 的唯一生成入口：swag → swagger2→OAS3 转换 → 剪枝 → 具名响应 → 双份落盘。

为什么要有这个脚本
------------------
前端 `npm run openapi` 读的是**仓库根目录 `openapi.json`**（OAS3，非 swag 的 swagger2 产物）。
此前根 openapi.json 没有任何生成脚本，是某次手工/一次性命令凑出来的，
于是出现两个问题：
  ① 它停在旧快照（248 paths / 322 ops，比 swag 少 12 个 path），改动不会自动跟上；
  ② 它把 swag 导出的四套同义 DTO（dto.* / service.* / internal_handler.* / model.*）
     全量塞进 components.schemas（479 个），其中一大批没有任何接口引用 —— 前端按它生成
     SDK 会拿到一堆不可达模型。
本脚本把「swag → 转换 → 剪枝 → 落盘」固化成一条命令，产物两份：
  · `openapi.json`（仓库根，**前端消费的那份**）
  · `exports/openapi.json`（对照/快照副本，`scripts/cmp-js-go-fields.py` 等工具读它）

用法
----
    .venv/Scripts/python.exe scripts/gen-openapi.py            # 全量：跑 swag + 转换 + 落盘
    .venv/Scripts/python.exe scripts/gen-openapi.py --no-swag   # 跳过 swag（swagger.json 已是最新时）
    .venv/Scripts/python.exe scripts/gen-openapi.py --swagger docs/swagger/swagger.json
    .venv/Scripts/python.exe scripts/gen-openapi.py --check     # 只校验产物，不落盘

退出码：0 正常；1 参数错误 / swag 失败；2 --check 发现断言不通过。
"""

import argparse
import importlib.util
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SWAGGER_JSON = ROOT / "docs" / "swagger" / "swagger.json"
OUT_ROOT = ROOT / "openapi.json"
OUT_EXPORTS = ROOT / "exports" / "openapi.json"
GEN = ROOT / "scripts" / "gen-apifox-enhanced.py"


def load_generator():
    """把 gen-apifox-enhanced.py 当模块导入（文件名带连字符，只能走 spec 加载）。"""
    spec = importlib.util.spec_from_file_location("gen_apifox_enhanced", GEN)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def find_swag():
    """定位 swag 可执行文件：先 PATH，再 $(go env GOPATH)/bin。

    本机（Windows/MSYS）实测没有 make，swag 装在 GOPATH/bin 且不在 PATH ——
    所以必须自己找，否则脚本只能在特定 shell 里跑。
    """
    for name in ("swag", "swag.exe"):
        p = shutil.which(name)
        if p:
            return p
    try:
        gopath = subprocess.run(["go", "env", "GOPATH"], capture_output=True,
                                text=True, check=True).stdout.strip()
    except (OSError, subprocess.CalledProcessError):
        return None
    for name in ("swag.exe", "swag"):
        cand = Path(gopath) / "bin" / name
        if cand.exists():
            return str(cand)
    return None


def run_swag():
    """等价于 `make swag`（本机无 make，故直接调 swag）。

    `--exclude tmp,internal/dto` 一个参数都不能丢：
      · 不排 tmp → tmp/deploy-pkg 之类的整项目副本被当包扫入，definitions 被污染；
      · 不排 internal/dto → schema 名变成 github_com_..._internal_dto.UserDto。
    """
    swag = find_swag()
    if not swag:
        print("✗ 找不到 swag 可执行文件（PATH 与 $(go env GOPATH)/bin 都没有）")
        print("  安装：go install github.com/swaggo/swag/cmd/swag@latest")
        return False
    log = Path(tempfile.gettempdir()) / "swag-gen-openapi.log"
    cmd = [swag, "init", "-g", "cmd/server/main.go", "-o", "docs/swagger",
           "--parseDependency", "--parseInternal", "--exclude", "tmp,internal/dto"]
    print(f"→ swag: {' '.join(cmd)}")
    r = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True)
    log.write_text((r.stdout or "") + (r.stderr or ""), encoding="utf-8")
    if r.returncode != 0:
        print(f"✗ swag 失败 exit={r.returncode}，日志 {log}")
        print((r.stdout or "")[-2000:])
        print((r.stderr or "")[-2000:])
        return False
    blob = ((r.stdout or "") + (r.stderr or "")).lower()
    bad = [w for w in ("unsupported", "any is", "cannot find", "declared multiple")
           if w in blob]
    if bad:
        print(f"⚠ swag 日志含告警关键字 {bad}（exit=0 但可能出了残缺 definitions），"
              f"详见 {log}")
    return True


def build_spec(doc, gen):
    """swagger2 文档 → 成品 OAS3 文档（转换 + 剪枝 + 具名响应）。"""
    o3 = gen.swagger2_to_oas3(doc)
    base = doc.get("basePath") or ""
    o3["servers"] = [{"url": base or "/", "description": "当前服务（相对路径，随部署域名走）"}]
    o3["info"] = dict(o3.get("info") or {})
    o3["info"].setdefault("version", "1.0.0")
    before = len((o3.get("components") or {}).get("schemas") or {})
    # 增强每个操作：补 200 示例 / 常见错误响应 / 默认字段。
    #
    # 为什么必须做（2026-11-28 收口修复）：这段逻辑原在 gen-apifox-enhanced.main() 里，
    # 只走 main() 的 Apifox 产物有示例；本脚本只调 swagger2_to_oas3 就会漏掉，
    # 结果 frontend 拿到的根 openapi.json 里 334 个响应**一个 example 都没有**。
    # 与 Apifox 看到的 spec 割裂，且前端正是照示例调试的（交接单 §三.1）。
    for _path, _method, _op in iter_ops(o3):
        gen.enhance_op(_path, _method, _op)
    dropped, missing = gen.prune_unreachable_schemas(o3)
    hoisted = gen.hoist_duplicate_responses(o3)
    return o3, before, dropped, missing, hoisted


def stats(doc):
    ops = sum(1 for _, _, _ in iter_ops(doc))
    bodies = sum(1 for _, _, op in iter_ops(doc) if "requestBody" in op)
    multipart = sum(1 for _, _, op in iter_ops(doc)
                    if "multipart/form-data" in (op.get("requestBody") or {}).get("content", {}))
    schemas = len((doc.get("components") or {}).get("schemas") or {})
    return dict(paths=len(doc.get("paths") or {}), ops=ops, schemas=schemas,
                request_bodies=bodies, multipart=multipart)


def iter_ops(doc):
    for path, item in (doc.get("paths") or {}).items():
        for method, op in (item or {}).items():
            if method == "parameters" or not isinstance(op, dict):
                continue
            yield path, method, op


def ref_prefix_audit(doc):
    """统计 $ref 前缀分布：必须全在 #/components/ 下（swagger2 的 #/definitions/ 会静默失效）。"""
    found = {}

    def walk(node):
        if isinstance(node, dict):
            for k, v in node.items():
                if k == "$ref" and isinstance(v, str):
                    head = v.split("/")[1] if v.startswith("#/") and "/" in v[2:] else v
                    prefix = "#/" + head + "/" if v.startswith("#/") else v
                    found[prefix] = found.get(prefix, 0) + 1
                else:
                    walk(v)
        elif isinstance(node, list):
            for it in node:
                walk(it)

    walk(doc.get("paths") or {})
    walk(doc.get("components") or {})
    return found


def check(doc):
    """产物断言：不过就 exit 2。"""
    s = stats(doc)
    bad = []
    for path, method in (("/article/{id}/like", "post"), ("/auth/sms/send", "post"),
                         ("/user/password/change", "post"), ("/auth/sms/login", "post"),
                         ("/user/password/reset", "post"), ("/user/email/verification", "post"),
                         ("/article/{id}/share", "post")):
        op = (doc.get("paths") or {}).get(path, {}).get(method) or {}
        if "requestBody" not in op:
            bad.append(f"{path} {method.upper()} 缺 requestBody")
    for path in ("/upload/file", "/emoji/upload"):
        op = (doc.get("paths") or {}).get(path, {}).get("post") or {}
        mp = (op.get("requestBody") or {}).get("content", {}).get("multipart/form-data")
        if not mp:
            bad.append(f"{path} 缺 multipart/form-data")
        else:
            f = (mp.get("schema") or {}).get("properties", {}).get("file") or {}
            if (f.get("type"), f.get("format")) != ("string", "binary"):
                bad.append(f"{path} 的 file 不是 string/binary（实际 {f}）")
    prefixes = ref_prefix_audit(doc)
    off = {k: v for k, v in prefixes.items() if not k.startswith("#/components/")}
    if off:
        bad.append(f"$ref 前缀越界 {off}")
    # 基线随端点增减同步：新增/删除端点时必须改这里，否则 --check 会一直报不符。
    # 260/334 → 261/335（2026-12-02 新增 GET /user/certification/types 认证身份类型列表）
    # 261/335 → 263/337（2026-12-10 T-51 新增用户推荐 recent / random 两个公开端点）
    # 263/337 → 264/338（2026-12-11 F-023 新增 GET /user/sitemap 供 sitemap 构建期无鉴权拉取）
    if s["paths"] != 264 or s["ops"] != 338:
        bad.append(f"paths/ops 不是 264/338（实际 {s['paths']}/{s['ops']}）")
    return bad, s, prefixes


def main():
    ap = argparse.ArgumentParser(description="生成根 openapi.json（swag → OAS3 → 剪枝）")
    ap.add_argument("--swagger", default=str(SWAGGER_JSON), help="swag 产物路径")
    ap.add_argument("--no-swag", action="store_true", help="跳过 swag，直接用现有 swagger.json")
    ap.add_argument("--check", action="store_true", help="只校验现有产物，不写盘")
    ap.add_argument("--out", default=str(OUT_ROOT), help="根 openapi.json 输出路径")
    ap.add_argument("--out-exports", default=str(OUT_EXPORTS), help="exports 副本输出路径")
    args = ap.parse_args()

    if args.check:
        p = Path(args.out)
        if not p.exists():
            print(f"✗ {p} 不存在")
            return 2
        doc = json.loads(p.read_text(encoding="utf-8"))
        bad, s, prefixes = check(doc)
        print(f"=== {p} ===")
        print(f"  paths={s['paths']} ops={s['ops']} schemas={s['schemas']} "
              f"requestBody={s['request_bodies']} multipart={s['multipart']}")
        print(f"  $ref 前缀: {prefixes}")
        for b in bad:
            print(f"  ✗ {b}")
        return 2 if bad else 0

    if not args.no_swag and not run_swag():
        return 1

    src = Path(args.swagger)
    if not src.exists():
        print(f"✗ 找不到 {src}")
        return 1
    doc = json.loads(src.read_text(encoding="utf-8"))
    if doc.get("swagger") != "2.0":
        print(f"⚠ 输入不是 swagger 2.0（openapi={doc.get('openapi')}），"
              f"只做剪枝与具名响应，不做版本转换")
        o3 = doc
        before = len((o3.get("components") or {}).get("schemas") or {})
        gen = load_generator()
        dropped, missing = gen.prune_unreachable_schemas(o3)
        hoisted = gen.hoist_duplicate_responses(o3)
    else:
        gen = load_generator()
        o3, before, dropped, missing, hoisted = build_spec(doc, gen)

    s = stats(o3)
    for out in (Path(args.out), Path(args.out_exports)):
        out.parent.mkdir(parents=True, exist_ok=True)
        out.write_text(json.dumps(o3, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

    print("\n=== 生成结果 ===")
    print(f"  paths={s['paths']}  ops={s['ops']}  requestBody={s['request_bodies']}  "
          f"multipart={s['multipart']}")
    print(f"  schemas: {before} → {s['schemas']}（剪掉不可达 {len(dropped)}）")
    if dropped:
        fam = {}
        for n in dropped:
            fam[n.split(".")[0] if "." in n else "(无前缀)"] = \
                fam.get(n.split(".")[0] if "." in n else "(无前缀)", 0) + 1
        print(f"  剪枝分布: {fam}")
    if missing:
        print(f"  ⚠ 引用了不存在的 schema（{len(missing)}）: {missing[:5]}")
    for alias, code, ops in hoisted:
        print(f"  components.responses.{alias} ← {len(ops)} 个操作（{code}）: {ops}")
    prefixes = ref_prefix_audit(o3)
    print(f"  $ref 前缀: {prefixes}")
    print(f"  → {args.out}\n  → {args.out_exports}")
    bad, _, _ = check(o3)
    if bad:
        print("\n⚠ 断言未通过（可能是其他成员尚未补齐的部分）：")
        for b in bad:
            print(f"  ✗ {b}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
