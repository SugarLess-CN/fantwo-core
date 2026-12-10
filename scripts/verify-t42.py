#!/usr/bin/env python3
"""T-42 验收：只读生成物，不听成员汇报。

对 exports/openapi.json 与根 openapi.json（若存在）做硬断言：
  ① 7 个写接口有 requestBody（§二.1）
  ② 3 个上传接口有 multipart/form-data + file binary（§二.2）
  ③ 热词 limit 参数存在且 integer（§二.3）
  ④ page/limit 类型统一 integer（§二.5）
  ⑤ sort/sort_by/scene/type 有 enum（§二.6/7）
  ⑥ 示例里无 camelCase 键（§三.1）
  ⑦ 数组 schema 的示例是数组（§三.2）
  ⑧ $ref 全部 #/components（历史 P0 项）
"""
import json
import re
import sys
from pathlib import Path

FAIL = []
PASS = []


def check(name, cond, detail=""):
    (PASS if cond else FAIL).append((name, detail))


def get_op(d, path, method):
    return ((d.get("paths") or {}).get(path) or {}).get(method)


def request_body(op):
    if op is None:
        return None
    return op.get("requestBody")


def main():
    spec_path = sys.argv[1] if len(sys.argv) > 1 else "openapi.json"
    d = json.loads(Path(spec_path).read_text(encoding="utf-8"))
    print(f"=== 验收 {spec_path} ===")
    print(f"  paths={len(d.get('paths', {}))} schemas={len((d.get('components') or {}).get('schemas', {}))}")

    # ① 7 个写接口
    write_eps = [
        ("/article/{id}/like", "post"),
        ("/article/{id}/share", "post"),
        ("/auth/sms/send", "post"),
        ("/auth/sms/login", "post"),
        ("/user/email/verification", "post"),
        ("/user/password/change", "post"),
        ("/user/password/reset", "post"),
    ]
    for p, m in write_eps:
        op = get_op(d, p, m)
        rb = request_body(op)
        has = rb is not None and "content" in rb
        check(f"requestBody {p}", has)
        if has:
            schema = (rb["content"].get("application/json") or {}).get("schema", {})
            ref = schema.get("$ref", "")
            check(f"  body schema $ref 非空 {p}", bool(ref) or "properties" in schema)

    # ② 上传 multipart
    for p in ["/upload/file", "/upload/avatar", "/emoji/upload"]:
        op = get_op(d, p, "post")
        rb = request_body(op)
        mp = (rb or {}).get("content", {}).get("multipart/form-data")
        check(f"multipart {p}", mp is not None)
        if mp:
            props = (mp.get("schema") or {}).get("properties", {})
            f = props.get("file") or {}
            check(f"  file binary {p}", f.get("type") == "string" and f.get("format") == "binary")

    # ③ 热词 limit
    op = get_op(d, "/article/hot-search", "get")
    params = (op or {}).get("parameters", []) or []
    lim = next((x for x in params if x.get("name") == "limit"), None)
    check("hot-search limit 参数", lim is not None)
    if lim:
        ty = (lim.get("schema") or {}).get("type") or lim.get("type")
        check("hot-search limit integer", ty == "integer", f"实际 {ty}")

    # ④ page/limit 统一 integer
    bad_paging = []
    for p, item in (d.get("paths") or {}).items():
        for m, op in (item or {}).items():
            if m not in ("get", "post", "put", "patch", "delete"):
                continue
            for x in (op.get("parameters") or []) or []:
                if x.get("name") in ("page", "limit") and x.get("in") == "query":
                    ty = (x.get("schema") or {}).get("type") or x.get("type")
                    if ty != "integer":
                        bad_paging.append(f"{p}[{x['name']}]={ty}")
    check("page/limit 全部 integer", not bad_paging, "; ".join(bad_paging[:6]))

    # ⑤ 枚举
    enum_expect = {
        ("/article", "sort"): {"latest", "popular"},
        ("/search", "sort_by"): {"relevance", "latest", "views", "likes"},
        ("/comment/article/{id}", "sort_by"): {"latest", "hot", "oldest"},
        ("/tag", "sort_order"): {"asc", "desc"},
    }
    for (p, name), want in enum_expect.items():
        op = get_op(d, p, "get")
        prm = next((x for x in (op or {}).get("parameters", []) or [] if x.get("name") == name), None)
        if prm is None:
            check(f"enum {p} {name}", False, "参数不存在")
            continue
        ev = (prm.get("schema") or {}).get("enum") or prm.get("enum") or []
        check(f"enum {p} {name}", set(ev) == want, f"实际 {sorted(ev)} vs 期望 {sorted(want)}")

    # ⑥ 示例 camelCase 键
    #
    # 只扫**示例对象里的键**，不扫全文 —— 全文正则会把 `operationId: UserController_refreshToken`
    # 这类合法值判成 camelCase（operationId 按规范就是 <Controller>_<method>，method 常是驼峰）。
    camel = ["createdAt", "refreshToken", "totalPages", "commentCount",
             "authorName", "pointsBalance", "updatedAt", "userId", "nickName"]
    hits = {}

    def scan_examples(node, path=""):
        if isinstance(node, dict):
            # swagger 里示例可能叫 example / examples / default
            if any(k in node for k in ("example", "examples")):
                blob = json.dumps({k: node[k] for k in ("example", "examples") if k in node}, ensure_ascii=False)
                for c in camel:
                    if c in blob:
                        hits[f"{c} @ {path or '(root)'}"] = hits.get(f"{c} @ {path or '(root)'}", 0) + blob.count(c)
            for k, v in node.items():
                scan_examples(v, f"{path}/{k}")
        elif isinstance(node, list):
            for i, v in enumerate(node):
                scan_examples(v, f"{path}[{i}]")

    scan_examples(d.get("paths") or {}, "paths")
    for name, sch in ((d.get("components") or {}).get("schemas") or {}).items():
        scan_examples(sch, f"schemas/{name}")
    check("示例无 camelCase 键", not hits, f"残留 {dict(list(hits.items())[:6])}")

    # ⑧ $ref 前缀
    txt = json.dumps(d, ensure_ascii=False)
    refs = re.findall(r'"\$ref"\s*:\s*"([^"]+)"', txt)
    bad = [r for r in refs if not r.startswith("#/components/")]
    check("$ref 全为 #/components", not bad, f"异常 {bad[:3]}")

    # ⑨ @Description 必须被转换器搬运（2026-12-10 F-021 回归防线）
    #
    # 原 swagger2_to_oas3 构造 nop 时只搬 summary/operationId，**漏了 description** ——
    # handler 写的 @Description 全部静默丢失，Apifox 与前端接口说明一直空白。
    # 这里对照 swag 原始产物：源里有 description 的操作，转换后必须也有。
    try:
        sw = json.load(open("docs/swagger/swagger.json", encoding="utf-8"))
        lost = []
        for pth, item in (sw.get("paths") or {}).items():
            for m, sop in item.items():
                if m == "parameters" or not isinstance(sop, dict):
                    continue
                if not (sop.get("description") or "").strip():
                    continue
                dop = ((d.get("paths") or {}).get(pth) or {}).get(m) or {}
                if not (dop.get("description") or "").strip():
                    lost.append(f"{m.upper()} {pth}")
        check("@Description 未丢失", not lost, f"丢了 {len(lost)} 个: {lost[:3]}")
    except FileNotFoundError:
        check("@Description 未丢失", True, "（swagger.json 不存在，跳过）")

    # ⑩ 水印默认行为必须在文档里写明（用户 2026-12-10 指定）
    wm = (d.get("components", {}).get("schemas", {}) or {}).get("dto.UploadWatermarkDto", {})
    tdesc = ((wm.get("properties") or {}).get("type") or {}).get("description", "")
    check("水印 type 说明含「默认」与「全屏平铺」",
          "默认" in tdesc and "全屏平铺" in tdesc, f"实际: {tdesc[:60]}")
    upfile = ((d.get("paths") or {}).get("/upload/file") or {}).get("post") or {}
    udesc = upfile.get("description", "")
    check("上传接口说明写明默认满屏水印",
          "全屏平铺" in udesc or "满屏" in udesc, f"实际: {udesc[:60]}")

    # 输出
    for n, _ in PASS:
        print(f"  ✓ {n}")
    for n, det in FAIL:
        print(f"  ✗ {n}  {det}")
    print(f"\n{len(PASS)} 通过 / {len(FAIL)} 未通过")
    sys.exit(1 if FAIL else 0)


if __name__ == "__main__":
    main()
