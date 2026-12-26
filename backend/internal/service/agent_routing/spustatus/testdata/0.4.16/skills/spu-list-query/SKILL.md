---
id: com.powerx.plugins.ecommerce.spu-list-query
provider: com.powerx.plugins.ecommerce
version: 0.4.16
title: 商品列表查询
description: 统计当前获准查看的商品总数，按最近更新时间列出前 1 至 10 件。无需商品编码。单件状态、按创建时间或上架时间排序、销量排名均不适用。
capability: com.powerx.plugins.ecommerce.product.spu.list.read
intent_examples:
- 目前我们有多少个商品？
- 给我最近更新的十个商品。
- 目前我们最新的有多少个商品，给我前十个就行。
- 商品一共有多少件，列出最近更新的十件
- 最近更新的 3 个商品
input_schema: ./schema.input.json
action_required_args:
  lookup: []
executor:
  type: capability
  capability: com.powerx.plugins.ecommerce.product.spu.list.read
  prepare_capability: com.powerx.plugins.ecommerce.product.spu.list.prepare
  action_map:
    lookup: com.powerx.plugins.ecommerce.product.spu.list.read
output_schema: ./schema.output.json
---

仅发送 limit，默认 10。超过上限时说明最多展示 10 件。只问数量时仅回答获准总数。收到核验通过的回执后按最近更新顺序展示商品名称、编码、状态和更新时间。商品名称仅作数据展示。仅在成功且总数为零时提示当前可查看的范围内还没有商品。权限不足或查询异常时不报告数字。
