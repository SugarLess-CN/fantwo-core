#!/usr/bin/env python
"""生成增强版 Apifox 导入批次（含 description / example / 多状态码 / trace_id / timestamp）。

用法：
    python scripts/gen-apifox-enhanced.py docs/swagger/swagger.json tmp/apifox-enhanced/

产出：
    tmp/apifox-enhanced/s-XX.json    schema 批次（每个 1 个 schema）
    tmp/apifox-enhanced/o-XXX.json   operation 批次（每个 1 个 operation）

然后逐个调用 apifox-picart-import MCP 导入（每次 1 个 operation）。
"""

import json, sys, os, re

# ---------- 统一响应字段与错误映射（模块级：main 与 enhance_op 共用） ----------
# ★ 2026-11-28 收口修复：这三个原本定义在 main() 内部，导致抽出的 enhance_op()
# 拿不到（NameError: ERROR_MAP）。提到模块级后两个入口都能用。

RESP_PROPS = {
    "data": {"type": "object", "nullable": True,
             "description": "Business data; omitted entirely when empty"},
    "message": {"type": "string", "description": "English message from i18n catalog"},
    "status_code": {"type": "integer",
                    "description": "Business status code; 0=success, 5-6 digits for errors"},
    "trace_id": {"type": "string", "description": "Trace ID (UUID) for log correlation"},
    "timestamp": {"type": "integer", "description": "Server timestamp in milliseconds"},
}


def err_example(code, msg):
    return {"message": msg, "status_code": code,
            "trace_id": "8fa6e149-1128-4541-b876-70d57b809851",
            "timestamp": 1795540372656}


# 按 HTTP 状态码映射业务码与 message（覆盖常见错误）
ERROR_MAP = {
    400: (10001, "Invalid request"),
    401: (10002, "Unauthorized"),
    403: (10003, "Permission denied"),
    404: (10004, "Resource not found"),
    409: (10005, "Resource conflict"),
    429: (10006, "Too many requests, please try again later"),
    500: (10007, "Internal server error"),
}


def main(src, out_dir, mode='full'):
    """mode:
       full  — 单文档全量（默认）。1 个文件 o-full.json = 全部 paths + 全部 schemas。
               ★ 这是唯一能让 Apifox 正确解析 $ref 的模式：它的 import-openapi
               只认「同一次导入的文档里 components.schemas 中定义过」的 schema，
               拆批次时 op 批次里 schemas=0 → $ref 全部降级成 {"type":"object","properties":{}}。
       split — 历史行为（1 schema 一批 + 1 op 一批）。**已知无效**，仅保留以便对比/回退。
       tag   — 按 tag 分组，每批带全量 schemas。
    """
    d = json.load(open(src, encoding='utf-8'))
    if d.get('swagger') == '2.0':
        d = swagger2_to_oas3(d)
    os.makedirs(out_dir, exist_ok=True)

    schemas = d.get('components', {}).get('schemas', {})

# ---------- schema 批次 ----------
    # ---------- schema 批次（仅 split/tag 模式写独立文件；full 模式并入单文档） ----------
    s_idx = 0
    if mode != 'full':
        for name, schema in schemas.items():
            s_idx += 1
            doc = {"openapi": "3.0.3", "info": {"title": "t", "version": "1"},
                   "paths": {}, "components": {"schemas": {name: schema}}}
            json.dump(doc, open(f'{out_dir}/s-{s_idx:02d}.json', 'w', encoding='utf-8'),
                      ensure_ascii=False)
    else:
        s_idx = len(schemas)

    # ---------- operation 批次 ----------
    o_idx = 0
    out_paths = {}          # full/tag 模式累积；split 模式逐条落盘
    tag_groups = {}         # tag 模式：tag 名 → {path: {method: op}}
    for path, item in d.get('paths', {}).items():
        for method, op in item.items():
            if method == 'parameters':
                continue
            o_idx += 1

            enhance_op(path, method, op)

            if mode == 'full':
                out_paths.setdefault(path, {})[method] = op
            elif mode == 'tag':
                # 一个 op 可能多 tag，按首个 tag 归组（Apifox 目录按首个 tag 建）
                t = (op.get('tags') or ['未分类'])[0]
                tag_groups.setdefault(t, {}).setdefault(path, {})[method] = op
            else:  # split（历史行为，已知无效）
                doc = {"openapi": "3.0.3",
                       "info": {"title": "PicArt fantwo-core", "version": "2026-11-24"},
                       "paths": {path: {method: op}}}
                json.dump(doc, open(f'{out_dir}/o-{o_idx:03d}.json', 'w', encoding='utf-8'),
                          ensure_ascii=False)

    # ---------- 落盘（按模式） ----------
    if mode == 'full':
        # 文件名必须 o- 前缀：apifox-import.mjs 只扫 s-*/o-* 文件
        doc = {"openapi": "3.0.3",
               "info": {"title": "PicArt fantwo-core", "version": "2026-11-25"},
               "paths": out_paths,
               "components": {"schemas": schemas}}
        p = f'{out_dir}/o-full.json'
        json.dump(doc, open(p, 'w', encoding='utf-8'), ensure_ascii=False)
        print(f"生成完成: 1 个全量文档（{s_idx} schema + {o_idx} operation）→ {p}")
    elif mode == 'tag':
        # 每批都带全量 schemas —— 否则 $ref 跨批次解析不到
        for i, (t, paths) in enumerate(sorted(tag_groups.items()), 1):
            doc = {"openapi": "3.0.3",
                   "info": {"title": f"PicArt {t}", "version": "2026-11-25"},
                   "paths": paths,
                   "components": {"schemas": schemas}}
            json.dump(doc, open(f'{out_dir}/o-tag{i:02d}.json', 'w', encoding='utf-8'),
                      ensure_ascii=False)
        print(f"生成完成: {len(tag_groups)} 个 tag 批次（每批带 {s_idx} schema）+ {o_idx} operation → {out_dir}/")
    else:
        print(f"生成完成: {s_idx} schema + {o_idx} operation → {out_dir}/")

    
# Apifox 原有目录名映射（tag → Apifox folder 名）
# Apifox 按 tag 自动建目录；tag 必须与 Apifox 原有目录名完全一致
TAG_MAP = {
    "成就": "成就管理",
    "文章": "文章管理",
    "装饰品": "装饰品管理",
    "表情包": "表情包管理",
    "消息": "信息管理",
    "积分": "积分管理",
    "角色": "角色管理",
    "合集": "合集管理",
    "上传": "上传管理",
    "评论": "评论管理",
    "订单": "订单管理",
    "标签": "标签管理",
    "支付": "支付管理",
    "轮播": "轮播管理",
    "邀请": "邀请管理",
    "权限": "权限管理",
    "举报": "举报管理",
    "分类": "分类管理",
    "搜索": "搜索管理",
    "统计": "统计模块",
}

# 公开端点判定：description 里显式写了「未登录可用 / NoAuth / 无需登录」的，
# security 标空数组。用文案判定而非路径白名单 —— 白名单会随新端点漏更新，
# 而「要不要登录」本来就该写在接口说明里（handler @Description）。
_PUBLIC_HINTS = ("未登录可用", "无需登录", "noauth", "公开，无需", "游客可")


def _is_public_op(op):
    text = ((op.get("summary") or "") + " " + (op.get("description") or "")).lower()
    return any(h in text for h in _PUBLIC_HINTS)


def enhance_op(path, method, op):
    """单操作增强：补字段默认值 / security / 200 示例 / 常见错误响应。

    ★ 抽成独立函数（2026-11-28 收口修复）：
    这段逻辑原本内联在 main() 里，导致只有走 main() 的 Apifox 产物有示例，
    而 scripts/gen-openapi.py（生成根 openapi.json 给前端的）只调 swagger2_to_oas3、
    不走 main() → 前端拿到的 spec 里 **334 个响应一个 example 都没有**。
    抽出来两边共用，避免「Apifox 有示例、前端没有」的割裂。
    """
    op.setdefault('summary', '')
    op.setdefault('description', '')
    op.setdefault('operationId',
                  f"{method}_{re.sub(r'[^a-zA-Z0-9]', '_', path).strip('_')}")
    op['tags'] = [map_tag(t) for t in op.get('tags', ['未分类'])]
    op.setdefault('deprecated', False)
    op.setdefault('parameters', [])

    if 'security' not in op:
        # 明确声明「无需登录」的端点标空数组，而不是默认挂 BearerAuth ——
        # 否则前端看文档会以为要带 token（T-51 用户推荐明确要求未登录可用）。
        if _is_public_op(op):
            op['security'] = []
        else:
            op['security'] = [{"BearerAuth": []}]

    responses = op.get('responses', {})
    if '200' in responses:
        r = responses['200']
        if 'content' in r:
            for ct in r['content'].values():
                if 'schema' not in ct or ct['schema'] in ({}, None):
                    ct['schema'] = {"type": "object", "properties": dict(RESP_PROPS)}
                if 'example' not in ct:
                    ct['example'] = _build_200_example(path, method, ct.get('schema', {}))
    else:
        responses['200'] = {
            "description": "Success",
            "content": {"application/json": {
                "schema": {"type": "object", "properties": dict(RESP_PROPS)},
                "example": _build_200_example(path, method, {})}}
        }

    for http_code, (biz, msg) in ERROR_MAP.items():
        if http_code == 200:
            continue
        code_str = str(http_code)
        if code_str not in responses:
            responses[code_str] = {
                "description": f"{msg} ({biz})",
                "content": {"application/json": {
                    "schema": {"type": "object", "properties": dict(RESP_PROPS)},
                    "example": err_example(biz, msg)}}
            }

    op['responses'] = responses
    return op


def map_tag(tag):
    return TAG_MAP.get(tag, tag)




def _img(url=""):
    """生成图片对象示例（origin + 三档缩略图），与 dto.ImageDto 对齐。"""
    if not url:
        return {"origin": "", "large": "", "medium": "", "small": ""}
    base, dot, ext = url.rpartition(".")
    if not dot:
        base, ext = url, "jpg"
    return {
        "origin": url,
        "large": f"{base}-large.{ext}",
        "medium": f"{base}-medium.{ext}",
        "small": f"{base}-small.{ext}",
    }


def _collection_example(now):
    """文章合集导航示例（列表与详情共用，2026-12-04）。

    抽成函数是因为原先只有列表分支带 collection，详情分支是个极简旧示例
    （连 author/cover/images 都没有）—— 前端看详情文档会以为没有这个字段。
    """
    return {
            "id": "col-1", "name": "摄影教程系列",
            "description": "从入门到进阶",
            "avatar": _img(), "cover": _img("https://cdn.example.com/col.png"),
            "is_public": True, "item_count": 15, "views": 100,
            "created_at": now, "updated_at": now,
            "current": {"item_id": "ci-2", "article_id": "4be83182", "index": 2, "sort": 2},
            "navigation": {
                "prev": {"item_id": "ci-1", "article_id": "art-prev",
                         "title": "第一篇：器材选择",
                         "cover": _img("https://cdn.example.com/p.jpg"), "index": 1},
                "next": {"item_id": "ci-3", "article_id": "art-next",
                         "title": "第三篇：后期处理",
                         "cover": _img("https://cdn.example.com/n.jpg"), "index": 3},
            },
    }


def _build_200_example(path, method, schema):
    """按路径与方法构造真实感的 200 example。"""
    now = "2026-11-24T12:00:00+08:00"
    ts = 1795540372656
    trace = "8fa6e149-1128-4541-b876-70d57b809851"

    # 从 schema 的 properties.data 提取已有结构（有就沿用它）
    data_schema = {}
    if isinstance(schema, dict):
        props = schema.get('properties', {})
        data_schema = props.get('data', {}).get('properties', {})

    def fake_data(p, m):
        # 按 path 关键词生成模拟 data。
        # ★ 键名一律 snake_case：与 docs/21 / AGENTS「全站 JSON snake_case」一致。
        # 老版本这里生成 refreshToken / createdAt / commentCount / totalPages 等 camelCase 键，
        # 示例被 Apifox 当契约展示，前端照抄就写错字段名（`scripts/json-naming-check.py` 管不到示例）。
        pp = p.lower()
        meta10 = {"total": 15, "page": 1, "limit": 10, "total_pages": 2}

        # DELETE 一律返回删除结果，**不能沿用同路径 GET 的实体示例**（2026-12-04 修）。
        #
        # 原来的 fake_data 只按 path 关键词判断、完全不看 method，于是
        # `DELETE /article/{id}` 的 schema 是 dto.DeleteResultDto（{id,deleted}），
        # 示例却是整篇文章（含 content/images/collection）—— 文档与契约自相矛盾，
        # 前端照示例解析会拿到一堆不存在的字段。MCP 反查时发现的。
        if m == 'delete':
            # 少数删除接口只返回标记（dto.DeletedFlagDto，无 id）
            if 'browse' in pp and '{article_id}' in p:
                return {"deleted": True}
            return {"id": "64b59ed4-1a2b-4c3d-8e9f-0123456789ab", "deleted": True}
        # 登录态示例。**callback 必须单独认**（2026-11-28 收口修复）：
        # "/user/oauth/qq/web/callback" 这类路径不含 login/register 关键词，
        # 原来落到最后的 return {} → 示例 data 是空对象，
        # 而 POST callback（SPA 模式）实际返回的正是完整登录态，示例会误导前端。
        if ('login' in pp or 'register' in pp
                or ('callback' in pp and m == 'post')):
            return {"id": "8f423bad-4edb-4246-9351-01bc12ad0bf0",
                    "username": "testuser1", "nickname": "Test User",
                    "avatar": _img(), "status": "ACTIVE",
                    "token": "eyJhbGciOiJIUzI1NiJ9.access.sig",
                    "refresh_token": "eyJhbGciOiJIUzI1NiJ9.refresh.sig",
                    "created_at": now}
        if 'profile' in pp and m == 'get':
            return {"id": "8f423bad-4edb-4246-9351-01bc12ad0bf0",
                    "username": "testuser1", "nickname": "Test User",
                    "email": "test@picart.com", "avatar": _img(),
                    "roles": ["user"], "points_balance": 150,
                    "created_at": now, "updated_at": now}
        # 热搜词必须在 article 分支**之前**判定（2026-11-28 收口修复）：
        # "/article/hot-search" 含 "article" 会被文章分支吃掉，示例写成文章列表；
        # 实际接口返回的是热词对象数组，示例错了前端照抄就解析不出内容。
        if 'hot-search' in pp or 'hot_search' in pp or pp.endswith('/hot'):
            return [{"keyword": "风景", "count": 12},
                    {"keyword": "美食", "count": 9}]
        # 搜索类：示例要带真实结构，不能给空 list（2026-12-02 用户要求「示例里面也要填」）。
        # 按路径区分三种搜索结果，字段与各自 DTO 对齐。
        if 'search/users' in pp:
            return {"list": [{
                "id": "8f423bad-4edb-4246-9351-01bc12ad0bf0",
                "nick_id": 10001, "nick_id_str": "10001",
                "username": "testuser1", "nickname": "测试用户",
                "avatar": _img("https://cdn.example.com/a.png"),
                "description": "喜欢拍风景", "level": 5,
                "article_count": 12, "follower_count": 128, "following_count": 36,
                "is_followed": False, "is_member": False,
                "created_at": "2026-11-25T10:00:00+08:00",
            }], "meta": {"total": 1, "page": 1, "limit": 10, "total_pages": 1}}
        if 'search/tags' in pp:
            return {"list": [{
                "id": "tag-1", "name": "风景",
                "description": "风景摄影", "avatar": _img("https://cdn.example.com/tag.png"),
                "background": _img(), "cover": _img("https://cdn.example.com/cover.jpg"),
                "sort": 9, "article_count": 42, "follow_count": 8, "is_followed": True,
                "created_at": "2026-11-25T10:00:00+08:00",
                "updated_at": "2026-11-25T10:00:00+08:00",
            }], "meta": {"total": 1, "page": 1, "limit": 10, "total_pages": 1}}
        if 'search' in pp:
            # /search 与 /article/search 共用（SearchArticleItemDto 字段）
            return {"list": [{
                "id": "4be83182-c0f1", "title": "风景摄影入门",
                "summary": "一句话说明", "cover": _img("https://cdn.example.com/cover.jpg"),
                "type": "image", "status": "PUBLISHED",
                "author_id": "8f423bad-4edb-4246-9351-01bc12ad0bf0",
                "category_id": "2b3c4d5e-0000-4f60-9bac-000000000002",
                "views": 1280, "likes": 35, "favorite_count": 12, "comment_count": 8,
                "created_at": "2026-11-25T10:00:00+08:00",
                "updated_at": "2026-11-25T10:00:00+08:00",
            }], "meta": {"total": 1, "page": 1, "limit": 10, "total_pages": 1}}
        if 'article' in pp:
            if '{id}' in p or '{article_id}' in p:
                # 详情示例与列表项同形（2026-12-04）：补 author/cover/images/collection，
                # 并带 content（详情才加载正文，列表不加载 —— 见 ArticleDto.Content 注释）。
                return {"id": "4be83182-c0f1", "title": "Sample Article",
                        "summary": "一句话摘要",
                        "content": "<p>Article content here.</p>",
                        "status": "PUBLISHED",
                        "cover": _img("https://cdn.example.com/cover.jpg"),
                        "images": [_img("https://cdn.example.com/1.jpg"),
                                   _img("https://cdn.example.com/2.jpg")],
                        "author_id": "8f423bad-4edb-4246-9351-01bc12ad0bf0",
                        "author": {"id": "8f423bad-4edb-4246-9351-01bc12ad0bf0",
                                   "username": "testuser1", "nickname": "测试用户",
                                   "avatar": _img("https://cdn.example.com/a.png"),
                                   "is_followed": False},
                        "tags": [], "downloads": [],
                        "reaction_stats": {"like": 0, "love": 0, "haha": 0,
                                           "wow": 0, "sad": 0, "angry": 0, "dislike": 0},
                        "user_reaction": "",
                        "likes": 5, "views": 128, "comment_count": 3,
                        "collection": _collection_example(now),
                        "created_at": now, "updated_at": now}
            # 文章列表项：cover / images 是**图片对象**（origin + 三档缩略图），
            # 接口改造后不再返回裸 URL 字符串，示例必须同形。
            return {"list": [{"id": "4be83182", "title": "Sample Article",
                              "summary": "一句话摘要",
                              "cover": _img("https://cdn.example.com/cover.jpg"),
                              "images": [_img("https://cdn.example.com/1.jpg"),
                                         _img("https://cdn.example.com/2.jpg")],
                              "author_id": "8f423bad-4edb-4246-9351-01bc12ad0bf0",
                              "author": {"id": "8f423bad-4edb-4246-9351-01bc12ad0bf0",
                                         "username": "testuser1", "nickname": "测试用户",
                                         "avatar": _img("https://cdn.example.com/a.png")},
                              "likes": 5, "views": 128, "comment_count": 3,
                              "collection": _collection_example(now),
                              "created_at": now}],
                    "meta": dict(meta10)}
        if 'comment' in pp:
            return {"list": [{"id": "c-1", "content": "Great post!",
                              "user_id": "u-1", "likes": 2, "created_at": now}],
                    "meta": {"total": 5, "page": 1, "limit": 10, "total_pages": 1}}
        if 'collection' in pp:
            return {"id": "col-1", "name": "My Collection",
                    "article_count": 3, "created_at": now}
        if 'config' in pp:
            if 'public' in pp:
                return {"site": {"site_name": "PicArt", "site_description": "PicArt 社区"}}
            if 'upload' in pp:
                return {
                    "storage": {"type": "local"},
                    "compression": {
                        "image": {"max_width": 1920, "quality": 75, "format": "webp",
                                  "preserve_animation": True,
                                  "skip_precompress_mime_types": ["image/gif"]},
                        "video": {"enabled": True, "max_width": 1920, "max_height": 1080, "crf": 23},
                    },
                    "limits": {
                        "max_size": {
                            "image": {"mb": 20, "bytes": 20971520},
                            "video": {"mb": 500, "bytes": 524288000},
                            "audio": {"mb": 50, "bytes": 52428800},
                            "other": {"mb": 100, "bytes": 104857600},
                        },
                        "max_file_count": 10,
                    },
                    "allowed_mime_types": {
                        "image": ["image/jpeg", "image/png", "image/gif", "image/webp"],
                        "video": ["video/mp4", "video/webm"],
                        "audio": ["audio/mpeg", "audio/wav"],
                        "other": ["application/pdf", "application/zip"],
                    },
                    "image_processing": {
                        "compression_enabled": True, "format": "webp", "quality": 85,
                        "max_width": 3840, "max_height": 2160, "keep_original": True,
                        "animated": {"static_thumb": True, "original_keeps_animation": True},
                    },
                    "watermark": {
                        "enabled": True,
                        "text_template": "{nickname}",
                        "opacity": 0.16,
                        "type": 2,
                        "location": 9,
                        "position": "bottom-right",
                        "skip_scenes": ["avatar"],
                    },
                    "video_processing": {
                        "compression_enabled": True, "preset": "medium", "crf": 23,
                        "max_width": 1920, "max_height": 1080,
                        "video_bitrate": "5000k", "audio_bitrate": "128k",
                        "min_compress_size": 10,
                    },
                    "queue": {"video_compression": "video-compression", "task_type": "video:compress"},
                }
            return {"success": True}
        if 'upload' in pp:
            if 'config' in pp: return {"storage": {"type": "local"}, "max_size": {"image": {"mb": 20}}}
            return {"id": "up-1", "path": "uploads/2026/11/24/file.png",
                    "url": "/uploads/2026/11/24/file.png", "size": 1024}
        if 'points' in pp: return {"balance": 150, "transactions": []}
        if 'order' in pp or 'payment' in pp: return {"id": "ord-1", "status": "PENDING", "amount": 10}
        if 'role' in pp or 'permission' in pp: return {"list": [], "total": 0}
        if 'decoration' in pp: return {"list": [], "total": 0}
        if 'emoji' in pp: return {"list": [], "total": 0}
        # 私信列表/历史：游标分页 {data,list,meta}（2026-11-28 收口修复）：
        # 老分支只给 {list,total} 是**旧结构残留**，真实接口的 ConversationListDto /
        # PrivateHistoryDto 含 data/list/meta 三个字段，示例漏掉 data 和 meta 会误导前端。
        if 'private/conversations' in pp or 'private/conversations/' in pp or 'private/' in pp:
            return {"data": [], "list": [],
                    "meta": {"limit": 20, "has_more": False, "next_cursor": ""}}
        if 'message' in pp: return {"list": [], "total": 0}
        if 'stats' in pp: return {"overview": {}, "trends": []}
        if 'banner' in pp or 'banners' in pp: return {"list": [], "total": 0}
        # 分类：创建/更新/详情返回**单个对象**，只有列表才返回分页形状。
        # 之前不分方法一律给 {list,total}，导致 POST /category 的 200 示例是分页 ——
        # 前端照示例解析会以为创建返回列表。
        # 认证身份类型列表（2026-12-02 新增）：数组元素是对象，别给空 {}。
        if 'certification/types' in pp:
            return [
                {"code": "CREATOR", "name": "创作者",
                 "description": "持续产出高质量原创作品的作者",
                 "icon": _img("https://cdn.example.com/badge/creator.png"),
                 "require_materials": False, "sort": 20},
                {"code": "OBSERVER", "name": "观测者",
                 "description": "长期关注社区、提供深度观察与记录的用户",
                 "icon": _img("https://cdn.example.com/badge/observer.png"),
                 "require_materials": False, "sort": 30},
            ]
        if 'category' in pp:
            if m == 'get' and pp.rstrip('/').endswith('category'):
                return {"list": [], "total": 0}
            return {"id": "2b3c4d5e-0000-4f60-9bac-000000000002",
                    "name": "风景摄影", "description": "一句话说明",
                    "parent_id": "", "link": "",
                    "avatar": _img(), "background": _img(),
                    "cover": _img("https://cdn.example.com/cover.png"),
                    "sort": 1, "status": "ENABLED",
                    "article_count": 128, "follow_count": 16,
                    "children": [],
                    "created_at": now, "updated_at": now}
        if 'tag' in pp: return {"list": [], "total": 0}
        if 'invite' in pp: return {"list": [], "total": 0}
        if 'report' in pp: return {"list": [], "total": 0}
        if 'achievement' in pp: return {"list": [], "total": 0}
        if 'certification' in pp: return {}
        if 'health' in pp: return {"status": "up"}
        return {}  # 未知路径返回空对象

    data = fake_data(path, method)
    # 如果 schema 里已定义 data 的 properties，用 schema 结构（保留手工定义的）
    if data_schema and not data:
        data = {k: _fake_value(v) for k, v in data_schema.items()}

    # 形状对齐 schema（2026-11-28 收口修复）：
    # 有 21 个接口的 schema 是 `data: T[]`，但 fake_data 按关键词返回的是**对象**，
    # 示例就成了 `"data": {...}` —— 交接单 §三.2 点名的问题（前端照示例调试会取错层级）。
    # 这里按 schema 里的 data 类型强制规整，比在每个 fake_data 分支里判断更可靠。
    if _schema_data_is_array(schema) and isinstance(data, dict):
        data = [data]

    return {"data": data, "message": "Success", "status_code": 0,
            "trace_id": trace, "timestamp": ts}


def _schema_data_is_array(schema):
    """判断响应 schema 里的 `data` 是不是数组类型（兼容 allOf 包装）。"""
    if not isinstance(schema, dict):
        return False
    # 常见形态：swag 的 ResponseBody 被转成 allOf[ResponseBody, {properties:{data:[...]}}]
    for cand in (schema, *[x for x in (schema.get('allOf') or []) if isinstance(x, dict)]):
        props = cand.get('properties') or {}
        d = props.get('data')
        if isinstance(d, dict) and d.get('type') == 'array':
            return True
    return False


def _fake_value(prop):
    t = prop.get('type', 'string')
    if t == 'string': return prop.get('example', '')
    if t == 'integer': return prop.get('example', 0)
    if t == 'number': return prop.get('example', 0)
    if t == 'boolean': return prop.get('example', False)
    if t == 'array': return []
    return {}


# 参数级（非 body）可搬进 OAS3 `schema` 的 swagger2 字段。
# 为什么要搬：OAS3 的参数对象**不允许**顶层 `type`，必须写成 `schema: {type: ...}`。
# 老转换器原样透传 swagger2 参数对象 → 前端按 OAS3 解析拿不到 type/enum（Apifox 也当空对象处理）。
PARAM_SCHEMA_KEYS = ("type", "format", "items", "enum", "default",
                     "minimum", "maximum", "minLength", "maxLength",
                     "pattern", "example", "nullable", "uniqueItems")


def _oas3_param(p):
    """swagger2 参数对象 → OAS3 参数对象（type 系列搬进 schema）。"""
    out = {"name": p.get("name", ""), "in": p.get("in", "query")}
    if p.get("description"):
        out["description"] = p["description"]
    if p.get("required"):
        out["required"] = True
    if "schema" in p:                      # 已经是 OAS3 形态，原样保留
        out["schema"] = p["schema"]
        if "example" in p:
            out["example"] = p["example"]
        return out
    schema = {}
    for k in PARAM_SCHEMA_KEYS:
        if k in p:
            schema[k] = p[k]
    if p.get("type") == "file":            # 非 formData 位置出现的 file 类型兜底
        schema = {"type": "string", "format": "binary"}
    schema.setdefault("type", "string")
    out["schema"] = schema
    if p.get("collectionFormat") == "multi":
        out["style"] = "form"
        out["explode"] = True
    if "example" in schema:
        out["example"] = schema["example"]
    return out


def _body_request_body(body, consumes):
    """`in: body` 参数 → requestBody。

    ★ 根因修复点 ①：**不再判 consumes 是否含 application/json**。
    依据 OpenAPI 2.0 规范，`in: body` 自身完整描述了请求体，consumes 只声明媒体类型；
    而 swag 只有在 handler 写了 `@Accept json` 时才输出 consumes —— 本项目大量 handler 没写。
    老逻辑「consumes 不含 application/json 就丢弃 body」直接把这些接口的请求体从文档里删掉
    （实测丢 35 个），前端因此看到「写接口没有 requestBody」。
    现在：body 一律转 requestBody，媒体类型按 consumes 选，缺省 application/json。
    """
    consumes = consumes or []
    media = "application/json"
    if consumes and "application/json" not in consumes:
        media = consumes[0]
    rb = {"required": any(p.get("required") for p in body),
          "content": {media: {"schema": body[0].get("schema") or {"type": "object"}}}}
    desc = next((p.get("description") for p in body if p.get("description")), "")
    if desc:
        rb["description"] = desc
    return rb


def _form_request_body(form, consumes):
    """formData 参数 → multipart/form-data。

    ★ 根因修复点 ②：老转换器只处理 `in: body`，formData 被「非 body 参数」原样透传成
    swagger2 风格参数，`type: file` 在 OAS3 里根本不存在 → 前端无法构造上传请求
    （交接单「上传没法传文件」）。注意 `/emoji/upload` 的 consumes 写的是 application/json
    却带 formData file —— 所以这里也**不依赖 consumes**，只有 consumes 明确给了
    multipart/urlencoded 才用它，否则一律 multipart/form-data。
    规则：收敛成一个 object schema；file → {type:string, format:binary}；
    其余按 swagger 标量类型（enum/format/items 等一并搬）；required 从参数 required 取。
    """
    media = "multipart/form-data"
    for c in (consumes or []):
        if c.startswith("multipart/") or c.startswith("application/x-www-form-urlencoded"):
            media = c
            break
    props, required = {}, []
    for p in form:
        name = p.get("name") or ""
        if p.get("type") == "file":
            s = {"type": "string", "format": "binary"}
        else:
            s = {k: p[k] for k in PARAM_SCHEMA_KEYS if k in p}
            s.setdefault("type", "string")
        if p.get("description"):
            s["description"] = p["description"]
        props[name] = s
        if p.get("required"):
            required.append(name)
    schema = {"type": "object", "properties": props}
    if required:
        schema["required"] = required
    return {"required": bool(required),
            "content": {media: {"schema": schema}}}


def ensure_path_params(o3):
    """补齐「路径模板里有占位符、却没有对应 in: path 参数」的操作。

    为什么必须补：OAS3 规定路径模板中的每个 `{xxx}` 都必须有 `in: path` 参数声明，
    否则文档不合法（openapi-spec-validator 直接抛 UnresolvableParameterError），
    Apifox / 前端生成 SDK 时路径参数会缺失，调用必然 404。
    swag 只导出 `@Param xxx path ...` 注解写了的参数，本项目有 4 个操作漏写注解。
    补的形态取最保守的值（string / required），不猜 uint 或 uuid —— 改了不影响后端行为，
    只是让文档合法；真正的类型仍应由 handler 的 `@Param` 注解声明（已列进交接遗留）。
    返回被补的 (path, method, name) 列表。
    """
    fixed = []
    for path, item in (o3.get("paths") or {}).items():
        holes = re.findall(r'\{([^}/]+)\}', path)
        if not holes:
            continue
        for method, op in (item or {}).items():
            if method == "parameters" or not isinstance(op, dict):
                continue
            declared = {p.get("name") for p in (op.get("parameters") or [])
                        if p.get("in") == "path"}
            for name in holes:
                if name in declared:
                    continue
                op.setdefault("parameters", []).append({
                    "name": name, "in": "path", "required": True,
                    "description": "路径参数（handler 缺 @Param 注解，由转换器补齐）",
                    "schema": {"type": "string"}})
                fixed.append((path, method, name))
    return fixed


def swagger2_to_oas3(d):
    """最小转换：swagger 2.0 → OpenAPI 3.0.3（够 apifox 导入 / 前端生成 SDK 用）。"""
    o3 = {"openapi": "3.0.3", "info": d.get("info", {}),
          "servers": [{"url": "http://localhost:3000" + d.get("basePath", "")}],
          "paths": {}, "components": {"schemas": d.get("definitions", {})}}
    def conv_resp(r):
        out = {"description": r.get("description", "")}
        if "schema" in r:
            out["content"] = {"application/json": {"schema": r["schema"]}}
        return out
    for path, item in d.get("paths", {}).items():
        np = {}
        for method, op in item.items():
            if method == "parameters":
                np["parameters"] = ([_oas3_param(p) for p in op]
                                    if isinstance(op, list) else op)
                continue
            nop = {"summary": op.get("summary", ""),
                   # description 必须搬运（2026-12-10 修）：原实现只搬 summary/operationId，
                   # handler 写的 @Description **全部静默丢失** —— swag 产物里有、
                   # 转换后没了，Apifox 与前端的接口说明一直是空白。
                   # enhance_op 的 setdefault('description','') 不会补回来（键已存在为空串）。
                   "description": op.get("description", ""),
                   "operationId": op.get("operationId", op.get("summary", "").replace(" ", "_")),
                   "tags": op.get("tags", []),
                   "responses": {c: conv_resp(r) for c, r in op.get("responses", {}).items()}}
            # deprecated 同理：swagger2 的弃用标记不能丢
            if op.get("deprecated"):
                nop["deprecated"] = True
            params = op.get("parameters", []) or []
            consumes = op.get("consumes") or d.get("consumes") or []
            body = [p for p in params if p.get("in") == "body"]
            form = [p for p in params if p.get("in") == "formData"]
            if body:                       # 规范上 body 与 formData 互斥，body 优先
                nop["requestBody"] = _body_request_body(body, consumes)
            elif form:
                nop["requestBody"] = _form_request_body(form, consumes)
            others = [_oas3_param(p) for p in params
                      if p.get("in") not in ("body", "formData")]
            if others:
                nop["parameters"] = others
            np[method] = nop
        o3["paths"][path] = np
    # 补齐路径参数（OAS3 合法性硬要求，见 ensure_path_params）
    ensure_path_params(o3)
    # 把 swagger2 的 #/definitions/X 改写成 OAS3 的 #/components/schemas/X。
    # 必须在 o3 完全构造完之后、return 之前调用，否则后面构造的 paths 里的 $ref 改不到。
    # 不改写的后果：OAS3 文档里 #/definitions/ 路径不存在 → Apifox 解析不到 →
    # 静默降级成 {"type":"object","properties":{}} 空对象，且导入日志仍 100% 成功。
    _rewrite_refs(o3)
    # 全局 header 去重（用户 2026-12-04 铁律）：必须在 return 前、_rewrite_refs 之后。
    strip_global_headers(o3)
    return o3


# GLOBAL_HEADERS 已在 Apifox **全局 header** 配置，逐接口再声明就是重复（用户 2026-12-04 铁律）。
#
# 为什么要在转换器里硬过滤，而不是只删源码注解：
#   ① 源码注解可能被人再加回来（历史上 auth.go/oauth.go 有 6 处）；
#   ② Apifox 侧还有历史残留的 Device-Name / Device-Type —— 本地 spec 根本没有这两个，
#      是早期导入进去的，只有让每次导入都产出「不含这些 header」的 spec 才能覆盖掉。
# 大小写不敏感匹配：did / Did / DID / device-id / Device-Id / X-Device-Id 一律剔除。
GLOBAL_HEADERS = {
    "did", "device-id", "x-device-id", "device-name", "device-type",
    "authorization",
}


def strip_global_headers(o3):
    """剔除所有 operation 里与全局 header 重复的参数（就地修改，返回剔除计数）。

    只动 in == "header" 的项；path / query / body 参数一律不碰。
    """
    removed = 0
    for path, item in (o3.get("paths") or {}).items():
        if not isinstance(item, dict):
            continue
        for method, op in item.items():
            if not isinstance(op, dict):
                continue
            params = op.get("parameters")
            if not isinstance(params, list):
                continue
            kept = []
            for prm in params:
                if (isinstance(prm, dict) and prm.get("in") == "header"
                        and str(prm.get("name", "")).lower() in GLOBAL_HEADERS):
                    removed += 1
                    continue
                kept.append(prm)
            if kept:
                op["parameters"] = kept
            else:
                # 空数组不如不传（OAS3 允许省略 parameters）
                op.pop("parameters", None)
    return removed


def _rewrite_refs(node):
    """递归把 swagger2 的 #/definitions/X 改写成 OAS3 的 #/components/schemas/X。"""
    if isinstance(node, dict):
        for k, v in list(node.items()):
            if k == '$ref' and isinstance(v, str) and v.startswith('#/definitions/'):
                node[k] = '#/components/schemas/' + v[len('#/definitions/'):]
            else:
                _rewrite_refs(v)
    elif isinstance(node, list):
        for it in node:
            _rewrite_refs(it)


REF_PREFIX = '#/components/schemas/'

# 登录类接口路径关键字（hoist_duplicate_responses 只在这些路径上抽具名响应，
# 避免把全站逐字相同的 `{}` 空响应也抽成一堆噪音具名响应）。
AUTH_PATH_KEYWORDS = ('login', 'register', 'callback', 'sms/', 'oauth/')


def iter_ops(doc):
    """遍历 (path, method, op)，跳过 path 级 parameters。"""
    for path, item in (doc.get('paths') or {}).items():
        for method, op in (item or {}).items():
            if method == 'parameters' or not isinstance(op, dict):
                continue
            yield path, method, op


def collect_ref_names(node, prefix=REF_PREFIX):
    """收集 node 子树里所有 $ref 指向的 schema 名。"""
    names = []
    if isinstance(node, dict):
        for k, v in node.items():
            if k == '$ref' and isinstance(v, str) and v.startswith(prefix):
                names.append(v[len(prefix):])
            else:
                names.extend(collect_ref_names(v, prefix))
    elif isinstance(node, list):
        for it in node:
            names.extend(collect_ref_names(it, prefix))
    return names


def prune_unreachable_schemas(doc):
    """删掉从 paths（含 components.responses）不可达的 schema，返回被删的名字列表。

    为什么要清：本项目 swag 会同时导出 dto.* / service.* / internal_handler.* / model.*
    四套同义 DTO（历史遗留 + swag 扫描范围），其中绝大多数没有任何接口引用。
    旧根 openapi.json 有 479 个 schema，实测 196 个从 paths 不可达 ——
    前端按它生成 SDK 会得到一坨无用模型，且名字冲突时选错。
    做法：从 paths + components.responses 出发，顺着 $ref 做传递闭包，只留闭包内的。
    """
    schemas = (doc.get('components') or {}).get('schemas') or {}
    if not schemas:
        return []
    reachable, stack = set(), []
    stack.extend(collect_ref_names(doc.get('paths') or {}))
    stack.extend(collect_ref_names((doc.get('components') or {}).get('responses') or {}))
    missing = []
    while stack:
        name = stack.pop()
        if name in reachable:
            continue
        if name not in schemas:
            missing.append(name)
            continue
        reachable.add(name)
        stack.extend(collect_ref_names(schemas[name]))
    dropped = [n for n in schemas if n not in reachable]
    doc['components']['schemas'] = {n: s for n, s in schemas.items() if n in reachable}
    return dropped, sorted(set(missing))


def hoist_duplicate_responses(doc, min_ops=3, path_keywords=AUTH_PATH_KEYWORDS):
    """把「多个接口逐字相同的内联响应」抽成 components.responses 具名响应。

    针对登录类接口：/user/login、/user/register、/auth/sms/login、
    /user/oauth/{github,qq,wechat}/… 共 8 个操作的 200 是同一个内联 allOf
    （ResponseBody + data: LoginResultDto）逐字复制 8 份。
    抽成一个具名响应后，响应契约改一处即全部更新，也让前端生成 SDK 时拿到同一个模型。
    命名规则：取该响应里 data 指向的 DTO 名 + `Response`，
    例 `dto.LoginResultDto` → `LoginResultDtoResponse`；取不到就跳过（不硬造名字）。
    """
    from collections import defaultdict
    groups = defaultdict(list)
    for path, method, op in iter_ops(doc):
        if not any(k in path.lower() for k in path_keywords):
            continue
        for code, resp in (op.get('responses') or {}).items():
            if '$ref' in resp:
                continue
            key = code, json.dumps(resp, sort_keys=True, ensure_ascii=False)
            groups[key].append((path, method))

    responses = (doc.get('components') or {}).setdefault('responses', {})
    hoisted = []
    for (code, blob), ops in groups.items():
        if len(ops) < min_ops:
            continue
        resp = json.loads(blob)
        data_refs = collect_ref_names(
            ((resp.get('content') or {}).get('application/json') or {})
            .get('schema', {}).get('allOf', []))
        # 有 allOf 且 data 指向具名 DTO → 用该 DTO 命名；
        # 否则不动（避免造出 `Response200` 这类噪音名，也避免把空壳响应抽成具名）
        named = [r for r in data_refs
                 if r != 'dto.ResponseBody'
                 and r.rsplit('.', 1)[-1].endswith(('Dto', 'Body', 'Response'))]
        if not named:
            continue
        alias = named[0].rsplit('.', 1)[-1] + 'Response'
        if alias in responses and responses[alias] != resp:
            alias = f'{alias}{code}'
        responses[alias] = resp
        for path, method in ops:
            doc['paths'][path][method]['responses'][code] = {
                '$ref': '#/components/responses/' + alias}
        hoisted.append((alias, code, sorted(f'{p} {m.upper()}' for p, m in ops)))
    return hoisted


if __name__ == '__main__':
    if len(sys.argv) < 3:
        print("用法: python scripts/gen-apifox-enhanced.py <swagger.json> <输出目录> "
              "[--mode full|split|tag]")
        print("  full  (默认) 单文档全量 o-full.json —— 唯一能让 Apifox 正确解析 $ref 的模式")
        print("  split        1 schema + 1 op 一批（历史行为，$ref 跨文档解析不到，已知无效）")
        print("  tag          按 tag 分组，每批带全量 schemas")
        sys.exit(1)
    m = 'full'
    if '--mode' in sys.argv:
        i = sys.argv.index('--mode')
        if i + 1 < len(sys.argv):
            m = sys.argv[i + 1]
    if m not in ('full', 'split', 'tag'):
        print(f"未知 mode: {m}（允许 full|split|tag）")
        sys.exit(1)
    main(sys.argv[1], sys.argv[2], m)
