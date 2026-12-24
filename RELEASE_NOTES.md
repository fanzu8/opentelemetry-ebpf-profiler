
抓 CPU 火焰图，自动识别语言（C、C++、Go、PHP、Python、Java、Node.js、Ruby、.NET 等），Linux amd64 静态编译无依赖，支持 Linux 4.18 低版本内核。


```bash
# 下载与解压
tar -xzf profile-capture-linux-amd64.tar.gz

# 抓取指定进程（--freq / -F 指定采样频率 Hz，默认 99）
./profile-capture --pid 12345 --duration 60 --freq 99 --output php.collapsed

# 按容器 ID（支持短 ID）
./profile-capture --container-id a1b2c3d4e5f6 --output container.collapsed

# 按 K8s Pod cgroup
./profile-capture --cgroup 'pod6a96cb0b' --output pod.collapsed

# 按线程名 + 进程名过滤（AND 组合）
./profile-capture --t-comm 'php*' --process php --output php.collapsed

# 终端 TUI 直接查看 .collapsed
./profile-capture --tui php.collapsed
# 可选 Grafana 柔和多色配色（默认 fire 经典暖红配色）
./profile-capture --tui php.collapsed --color-scheme grafana
```

# 时间轴火焰图（TUI 实时拖动 / 导出交互 SVG）

每次抓取会在 `<output>` 旁自动生成 `<output>.tl` 时间轴文件（记录每个样本的时间和 CPU 号），`.collapsed` 格式保持不变。

```bash
# 抓取时自动生成 php.collapsed 与 php.collapsed.tl
./profile-capture --pid 12345 --duration 60 --output php.collapsed

# 1. TUI 拉时间轴（自动加载旁边的 .tl，没有 .tl 则退化为静态火焰图）
./profile-capture --tui php.collapsed
# 可选 Grafana 柔和多色配色（默认 fire 经典暖红配色）
./profile-capture --tui php.collapsed --color-scheme grafana

# 2. 导出带时间轴的单文件交互 SVG（浏览器直接打开，零依赖，可直接发给别人）
./profile-capture --svg php.svg php.collapsed
./profile-capture --svg php.svg php.collapsed --color-scheme grafana
```

TUI 的时间轴放在火焰图下方；SVG 的**时间轴 + CPU 选择面板一起固定在浏览器窗口最底端**，不随火焰图缩放、搜索过滤、时间窗选择或页面滚动而移动，自适应浏览器宽度不横向溢出（画布会自动预留底部空间，滚到最底时最深的火焰图行也不会被挡住）。

SVG 顶部固定显示 `selected`（名称 + `value / self / focus / children`）和 `path`（超出宽度自动折行显示完整内容，下方火焰图自动让位；极长路径折行推出屏幕时点击后自动滚回顶部方便顺序阅读），点击色块选中并高亮，再按 `Reset` 或双击时间轴复位。

TUI 顶部固定三行 + 分隔线，且跟随 `l` 切换中英文：第 1 行 `文件: <折叠栈文件名>`（英文 `File:`），第 2 行 `当前选中: <名称> value/self/focus/children`（英文 `selected:`，名称过长省略中段保证数值完整），第 3 行 `调用路径: ...`（英文 `path:`，超宽用 `...` 截断，高度固定不跳动）；按 **`p`** 复制选中节点的**完整未截断 path** 到剪贴板（OSC 52，SSH 远程同样生效，状态栏提示 `已复制完整路径 (N 字符)`）。切换 CPU/时间窗/步长时保持选中同一节点，数值实时跟随更新（无样本区间保持选中并显示 `value: 0`）。

TUI 支持按 **`l`** 在中英文界面间实时切换（默认中文），快捷键说明统一采用 **`含义(键);`** 格式（语言切换项交叉显示：中文界面显示 `en(l)`，英文界面显示 `中文(l)`）。底部版式从上到下依次为：分隔横线、时间轴直方图、两侧带横线的选中区间括号 `----[=====]----`、时间刻度，以及下面固定三行说明：

```
状态: 时间范围: 17:42:54.272 ~ 17:43:08.168 (13.90s); 视图=火焰图; 步长: 粗/标/细; CPU: 全部; samples=446;
时间轴: 步长(1/2/3); 左([); 右(]); 左移({); 右移(}); 调左/右(tab); 缩放(+/-);
系统: 视图(v); 选框(↑↓←→); 聚焦(enter); 返回(bksp); 根(r); 搜索(/); 切CPU(c); 复位(0); 复制path(p); 语言(l); 退出(q);
```

- 状态行实时显示当前选中的时间范围和时长、视图模式、当前步长档位（`粗/标/细` 中高亮当前项）、CPU 和样本数。
- **颜色同步高亮**：时间轴区域顶部的全宽横线、选中区间括号线（`[` `]`）和直方图柱子的配色完全同步——**选中区间内的部分为蓝色高亮，区间外未选中的部分统一显示为白色**（不再是暗灰色），一眼就能看出当前框选的时间范围。
- `时间轴` 行集中放时间窗操作键：`[` `]` 移动当前左/右边缘（由 `调左/右(tab)` 控制），`{` `}`（Shift+`[`/`]`）整体左右平移时间段，`+/-` 缩放区间，`1/2/3` 步长档位。
- `系统` 行集中放视图、光标移动、聚焦缩放、返回、根节点、搜索、切 CPU、复位、`p` 复制完整 path、`l` 中英文切换和退出键。英文模式下三行对应变为 `State: Range: ...`、`Time: Step(1/2/3); ...`、`System: View(v); ...`。

## 内核态 cgroup / 容器预过滤

指定 `--cgroup` 或 `--container-id` 时，工具会在 eBPF 采样的最前端（栈展开和入队之前）先做一层内核态预过滤：从过滤条件里提取稳定的字面片段，沿当前线程的 cgroup 层级向上查找目录名，明显无关的进程直接丢弃，不再浪费 CPU 做栈回溯和用户态处理。

- 采用“宁可多放行、绝不错杀”的保守策略：通配符无法提取字面前缀、目录名过长、层级过深或内核读取异常时自动放行，交由用户态做完整精确匹配。
- 依赖内核开启 BTF（CO-RE 字段偏移自动适配）；若目标内核不支持或预过滤程序加载失败，会自动回退为纯用户态过滤，不影响抓取。

## 文件名防覆盖与 SVG 底部多选 CPU 面板

- 指定 `--output`、`--jsonl` 或 `--svg` 的文件如果已存在，不会覆盖原文件，而是自动把 `.1`、`.2` 加在**扩展名前面**依次保存（例如 `profile.1.collapsed`、`vscode.1.svg`、`ev.1.jsonl`），保证 `.svg` 等扩展名不变，浏览器可直接打开。时间轴文件跟随最终的 `.collapsed` 命名（`profile.1.collapsed.tl`），抓取日志里会打印实际写入的文件名。
- SVG 火焰图底部固定悬浮面板（从上到下为**时间轴 + CPU 选择面板**），始终钉在浏览器窗口最底端：单击任意多个 CPU 格子即可多选组合过滤，支持拖选、双击/Ctrl 单击单独看某核、`All / None / Invert` 快捷按钮。

## 配色方案与简写参数

- `--color-scheme` 新增简写参数 **`-s`**（别名 `--scheme`），取值支持简写：`fire`（或 **`f`**，默认暖色火焰系）和 `grafana`（或 **`g`**，Grafana 柔和多色包色板）。传入非法取值时会立即报错退出，不会静默回退成默认色。
- 修复了 TUI 配色不生效的问题：
  - 之前 TUI 色块使用 lipgloss 背景色，在 `TERM=xterm`、`TERM=screen` 等常见终端配置下会被降级到少数 16 色或直接吞掉颜色，导致 `fire` 和 `grafana` 看起来几乎一样。
  - 现在色块直接输出标准 xterm-256 背景色序列，并优化了 `fire` 的红-橙-琥珀色阶区分度，在各类 `TERM` 下 `fire` 与 `grafana` 都有明显不同的配色效果。
- 其它新增简写：`--jsonl` 可用 **`-j`**；`--process` 可用 **`-P`**（`--pid` 仍使用小写 `-p`）。

示例：
```bash
./profile-capture -P php -j php.jsonl -o php.collapsed      # -P 过滤进程名，-j 同时导出 JSONL
./profile-capture --tui php.collapsed -s g                  # -s g 即 --color-scheme grafana
./profile-capture --tui php.collapsed -s f                  # -s f 即 --color-scheme fire
./profile-capture --svg php.svg php.collapsed -s g
```
