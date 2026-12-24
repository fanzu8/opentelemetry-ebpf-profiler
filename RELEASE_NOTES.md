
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
```
