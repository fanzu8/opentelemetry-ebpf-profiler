
抓 CPU 火焰图，自动识别语言（C、C++、Go、PHP、Python、Java、Node.js、Ruby、.NET 等），Linux amd64 静态编译无依赖，支持 Linux 4.18 低版本内核。


```bash
# 下载与解压
tar -xzf profile-capture-linux-amd64.tar.gz

# 抓取指定进程
./profile-capture --pid 12345 --duration 60 --output php.collapsed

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

SVG 支持鼠标在时间轴上拖拽框选区间、拖左右边缘微调、双击复位，点击 CPU 色块过滤指定核，点击火焰图节点缩放、搜索框高亮函数。

## 内核态 cgroup / 容器预过滤

指定 `--cgroup` 或 `--container-id` 时，工具会在 eBPF 采样的最前端（栈展开和入队之前）先做一层内核态预过滤：从过滤条件里提取稳定的字面片段，沿当前线程的 cgroup 层级向上查找目录名，明显无关的进程直接丢弃，不再浪费 CPU 做栈回溯和用户态处理。

- 采用“宁可多放行、绝不错杀”的保守策略：通配符无法提取字面前缀、目录名过长、层级过深或内核读取异常时自动放行，交由用户态做完整精确匹配。
- 依赖内核开启 BTF（CO-RE 字段偏移自动适配）；若目标内核不支持或预过滤程序加载失败，会自动回退为纯用户态过滤，不影响抓取。
