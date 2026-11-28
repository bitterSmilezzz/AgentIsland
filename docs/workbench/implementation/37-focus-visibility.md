# 焦点可见（键盘用户看得见自己在哪）

检查项 `sup05.focusring`，脚本 `scripts/test-focus-visibility.mjs`。

## 为什么它不是 `sup05.keyboard` 的重复

`sup05.keyboard` 证明「Tab 能到达、Enter 能触发、Escape 能还焦点」——那是**可达**。
这一条证明的是**看得见**：到达的那一刻，屏幕上有没有一个环。

可达而不可见的界面，键盘用户会迷路；而这类缺陷在纯鼠标验收里完全隐形。

## 怎么驱动

必须用**真实按键**驱动，不能用 `element.focus()`：

- `:focus-visible` 只在浏览器判定「这是一次键盘交互」时才命中。程序化 focus 往往只触发 `:focus`，量到的样式是错的。
- 所以循环里每次都 `page.keyboard.press('Tab')`，再读 `document.activeElement` 的 computed style。

## 什么算「有环」

| 形态 | 判据 |
| --- | --- |
| outline | 宽度 ≥ 1px 且 `outline-style` 不是 `none` |
| box-shadow | 至少三个长度值，且**不全为 0** |

第二条刻意严格：`0 0 0 0 transparent` 是一种到处都有的「空壳 shadow」，长度全为 0，视觉上什么都没有。只数「有没有 shadow」会把空壳当成环。

另外断言焦点元素在**视口内**：焦点跑到视口外，用户同样看不见。

## 反例

注入 `*:focus-visible { outline: none !important; box-shadow: none !important; }` 后，探针必须把所有停靠点都报成无环。实测 **17/17 全部报出**。

## 实测

```
PASS: 工作台 17 个焦点停靠点全部有可见环且在视口内（反例报出 17 处无环）
```

（第一次只走 12 步就到上限，改到 24 步后共 17 个停靠点——上限设小了会把覆盖面当成全部。）

## 仍缺

多屏/DPI 需真实多屏环境（原生档）。
