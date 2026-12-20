---
id: com.powerx.plugins.ecommerce.spu-status-query
provider: com.powerx.plugins.ecommerce
version: 0.4.15
title: 电商商品状态查询
description: 按一个完整 SPU 编码查询当前租户内获准商品的状态。缺少编码时请用户补充。
intent_examples:
  - 请查一下 SPU 编码 PX-DEMO-001 当前是什么状态
  - 电商商品 PX-DEMO-002 处于什么状态
response_guidance:
  clarify_params:
    - 请提供完整的 SPU 编码。
action_required_args:
  lookup: [spu_code]
capability: com.powerx.plugins.ecommerce.product.spu.status.read
executor:
  type: capability
  capability: com.powerx.plugins.ecommerce.product.spu.status.read
  prepare_capability: com.powerx.plugins.ecommerce.product.spu.status.prepare
  action_map:
    lookup: com.powerx.plugins.ecommerce.product.spu.status.read
input_schema: ./schema.input.json
output_schema: ./schema.output.json
---

仅通过 Core 已绑定的 lookup 路由执行。先核对对象和权限，收到与本次操作匹配的有效回执后，按公开映射展示状态。缺少编码时要求补充，不猜测、不模糊搜索。
