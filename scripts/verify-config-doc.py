#!/usr/bin/env python3
"""核对 docs/36 配置手册与实际种子是否一致。

为什么需要：手册是手写的，种子会变。漏一个键前端就不知道有这个配置。
判据：①每个种子 key 都在文档里出现 ②敏感项都标了 🔒 ③分组数对得上。

用法：python scripts/verify-config-doc.py
数据来源：tmp/cfg/seeds.json（由 tmp/cfg/main.go 从 model.DefaultConfigSeeds 导出）
若文件不存在，先跑：go run -tags tmpool tmp/cfg/main.go
"""
import json
import os
import re
import sys

DOC = "docs/36-后端配置完全手册.md"
SEEDS = "tmp/cfg/seeds.json"


def main():
    if not os.path.exists(SEEDS):
        print(f"✗ 缺少 {SEEDS}，先跑: go run -tags tmpool tmp/cfg/main.go")
        return 2
    rows = json.load(open(SEEDS, encoding="utf-8"))
    doc = open(DOC, encoding="utf-8").read()

    fails = []

    missing = [r["Key"] for r in rows if r["Key"] not in doc]
    if missing:
        fails.append(f"文档未提及 {len(missing)} 个键: {missing[:5]}")

    sens = [r["Key"] for r in rows if r["Sensitive"]]
    # 敏感项必须在文档里带 🔒 标记（同行或紧邻）
    unmarked = []
    for k in sens:
        hit = False
        for line in doc.split("\n"):
            if k in line and "🔒" in line:
                hit = True
                break
        if not hit:
            unmarked.append(k)
    if unmarked:
        fails.append(f"敏感项未标 🔒: {unmarked}")

    groups = sorted({r["Group"] for r in rows})
    for g in groups:
        if f"`{g}`" not in doc:
            fails.append(f"分组 {g} 未在文档出现")

    n = len(rows)
    if f"**{n} 条" not in doc and f"= **{n}**" not in doc:
        fails.append(f"文档未写明种子总数 {n}")

    if fails:
        for f in fails:
            print("✗", f)
        return 1
    print(f"✓ 配置手册与种子一致：{n} 条 / {len(groups)} 组 / {len(sens)} 敏感项")
    return 0


if __name__ == "__main__":
    sys.exit(main())
