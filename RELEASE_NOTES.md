抓 CPU 火焰图，自动识别语言（C、C++、Go、PHP、Python、Java、Node.js、Ruby、.NET 等），Linux amd64 静态编译无依赖，支持 Linux 4.18 低版本内核。

下载并解压

```bash
curl -sSL https://github.com/fanzu8/opentelemetry-ebpf-profiler/releases/download/v0.0.1/profile-capture-linux-amd64.tar.gz | tar -xz
```

简单使用（其他参考 `./profile-capture --help`）

```bash
# 抓取指定进程（默认采样频率 99Hz）
./profile-capture -p 12345 -o pid.collapsed

# 按容器 ID（支持短 ID）
./profile-capture -cid a1b2c3d4e5f6 -o container.collapsed

# 按 K8s Pod cgroup
./profile-capture -C 'pod6a96cb0b' -o pod.collapsed

# 按线程名 + 进程名过滤（AND 组合）
./profile-capture --t-comm 'php*' --process php -o php.collapsed

# 终端 TUI 直接查看 .collapsed（按 l 可切换中英文）
./profile-capture --tui php.collapsed

# 导出交互式 SVG 火焰图（带时间轴与 CPU 过滤，浏览器直接打开）
./profile-capture --svg php.svg php.collapsed
```
