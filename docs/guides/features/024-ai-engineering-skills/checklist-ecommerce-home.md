# PowerXECommerce｜从「欢迎」页查商品列表

[用浏览器打开逐步图解](ecommerce-home-steps.html)　·　[打开智能会话](https://powerx.home.test/agent/sessions)

图解可以直接翻页预览，不会向 PowerX 发消息。

聊天区上方显示 **PowerXECommerce**，中间显示 **欢迎**，就从这里开始。[画面不一样？](#setup)

<a id="start"></a>
## 1　点「输入消息」

在页面最下方，点 **＋** 右边的灰字 **输入消息**。

**看到光标在框里闪动**，再做第 2 步。

## 2　输入下面这一句

```text
目前我们最新的有多少个商品，给我前十个就行
```

可以直接打字。要是复制了上面这句话，回到 PowerX，在输入框按 **⌘ V** 粘贴。

**整句话出现在输入框里**，再做第 3 步。

## 3　点绿色纸飞机

在同一个输入框最右边，点麦克风旁边的 **绿色纸飞机**。只点一次。

**看到自己的问题出现在聊天区**，等 PowerXECommerce 回复。

## 4　看回复

第一行应该写着「你目前可以查看 1 件商品」。

下面应该有 **一张商品卡**，能看到商品名、状态、编码和更新时间。

**两样都有就通过了。到这里可以停。** 这个试用账号只开放了 1 件商品，所以问前十件也只会显示 1 件。

---

<a id="setup"></a>
### 画面不一样？

- **还没打开页面**　点 [智能会话](https://powerx.home.test/agent/sessions)，用原来的 Home 账号登录。
- **看不见会话栏**　点聊天区左上角的 **› 展开面板**。窄屏下，智能体名称在聊天区上方。
- **名字不对**　点「＋ 新建会话」上方名字右侧的下拉箭头，在列表中选 **PowerXECommerce**。找不到时核对账号和租户，无需新建智能体。
- **还显示上次的聊天**　点名字下方绿色的 **＋ 新建会话**。左边会出现「未命名会话」，右边显示「欢迎」。[回到第 1 步](#start)

### 回复不一样？

- **只有「已连接」**　这是连接状态。先看自己的问题有没有出现在聊天区，已经发出就别重复点。
- **有数字，没有卡片**　检查第 2 步的问题末尾有没有「给我前十个就行」。
- **显示 0 件**　这次没有可见的商品。和本次预期的 1 件不符。
- **提示无法获取或执行失败**　这次没查成，数量未知。保留问题和回复文字即可，无需修改权限。反馈时遮住邮箱和商品编码，请勿发送密码或令牌。

### 还可以单独看这些练习

- [只查商品数量](ecommerce-home-steps.html#count)
- [按商品编码查状态](ecommerce-home-steps.html#status)
- [不带编码，等它追问](ecommerce-home-steps.html#clarify)
- [刷新后找回回复](ecommerce-home-steps.html#history)
- [试试一次查 11 件](ecommerce-home-steps.html#limit)

[后续练习的文字版](usecase-ecommerce-product-list.md#practice)　·　[核对商品状态](usecase-ecommerce-product-status.md#check-product)　·　[上次实测记录](../../../../specs/024-ai-engineering-skills/ecommerce-spu-list-acceptance.md#spu-defaults)
