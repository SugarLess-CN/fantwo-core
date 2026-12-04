#!/usr/bin/env python3
"""Apifox 导入铁律验收：全局 header 不得逐接口声明（用户 2026-12-04 指定）。

检查三份产物里 `in: header` 的参数数量必须为 0：
  · openapi.json          （前端 npm run openapi 读的）
  · exports/openapi.json  （工具链读的副本）
  · tmp/apx/*.json        （Apifox 导入批次，存在时才查）

为什么要有这个脚本：
  ① handler 注解可能被人再加回 `@Param did header ...`；
  ② 转换器的 strip_global_headers 可能被误删；
  两者任一发生，spec 里就会重新出现重复 header，导入后污染 Apifox。
  光靠人眼看 335 个 operation 不现实，必须有断言。

用法：
    python scripts/verify-apifox-rules.py            # 全部通过 exit 0，否则 exit 1
"""
import glob
import json
import os
import sys

# 与 gen-apifox-enhanced.py::GLOBAL_HEADERS 同源（改一处要同步另一处）
GLOBAL_HEADERS = {
    "did", "device-id", "x-device-id", "device-name", "device-type", "authorization",
}


def scan(path):
    """返回 [(http_method, api_path, header_name), ...]，只列命中全局清单的。"""
    with open(path, encoding="utf-8") as f:
        doc = json.load(f)
    hits = []
    total_header = 0
    for api_path, item in (doc.get("paths") or {}).items():
        if not isinstance(item, dict):
            continue
        for method, op in item.items():
            if method == "parameters" or not isinstance(op, dict):
                continue
            for prm in op.get("parameters") or []:
                if not isinstance(prm, dict) or prm.get("in") != "header":
                    continue
                total_header += 1
                name = str(prm.get("name", ""))
                if name.lower() in GLOBAL_HEADERS:
                    hits.append((method.upper(), api_path, name))
    return hits, total_header


def main():
    targets = ["openapi.json", "exports/openapi.json"]
    targets += sorted(glob.glob("tmp/apx/*.json"))
    failed = 0
    checked = 0
    for t in targets:
        if not os.path.exists(t):
            print(f"  跳过（不存在）: {t}")
            continue
        checked += 1
        hits, total = scan(t)
        if hits:
            failed += 1
            print(f"✗ {t}: 发现 {len(hits)} 处全局 header 逐接口声明")
            for m, p, n in hits[:10]:
                print(f"    {m:6} {p}  →  {n}")
            if len(hits) > 10:
                print(f"    ...另有 {len(hits) - 10} 处")
        elif total:
            failed += 1
            print(f"✗ {t}: 仍有 {total} 个 in:header 参数（应全部走全局）")
        else:
            print(f"✓ {t}: in:header 参数 0 个")
    if checked == 0:
        print("没有可检查的产物，先跑 scripts/gen-openapi.py")
        return 1
    print()
    if failed:
        print(f"{failed} 份产物不合格 —— 全局 header 必须在 Apifox 全局配置，不逐接口声明")
        return 1
    print(f"{checked} 份产物全部合格（全局 header 零重复）")
    return 0


if __name__ == "__main__":
    sys.exit(main())
