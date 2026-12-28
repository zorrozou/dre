# OS02a · 可读交付名与目录授权

默认仍用候选 ID 和 `.bin` 交付。需要在输出目录辨认文件时，可在文件系统恢复计划加 `--portable-names`，纯 Go 入口使用 `Request.PortableNames`。此选择会进入授权 ID 和算法版本，旧授权不允许改开关。可读名会在输出目录披露命中的原始末级名称或流名，涉及隐私时保持默认。计划中的输出目录必须独立，先核对源和接收范围。

## 生成与恢复

- `internal/catalog.WholeName` 只接受完整映射、大小一致、可交付且身份匹配的对象。只看已证明的可见或已删链接。指定目录后，只从该目录内选择按原始 UTF-8 字节序最小的已确认路径。仅提取最后一段。隐藏、未解码、推测、缺父证据的链接不能贡献标签。保留全部链接和证据供 `query --tree`、`explain` 复核。
- 例子为 `DRE-正常_报告.txt+ext4-<完整的64位十六进制编号>.bin`。命名流增加 `-stream-` 和最多 24 字节的标签。名称仅保留 Unicode 字母、十进制数字和 `._-`，其他连续字符合为下划线，去除两端标点，最多 80 个 UTF-8 字节，保留 `.trimmed` 后仍不超过 200 字节。前缀让设备保留字不单独成为文件名。标题截短、大小写折叠和替换后重名时，仍凭完整候选编号区分。没有可用标题时保持默认。
- 片段、按预算截断的交付、假设填充、雕刻和未知路径都沿用原规则。`--trim` 单独产物附 `.trimmed`。不按不可信路径创建目录，不覆盖，不恢复原始扩展名的关联执行语义。控制文件、临时名、原始块文件与候选编号各自沿用原有语法。
- 同一选择用于导出、复制预算、并发保留、读取已完成记录和离线复核。先检查预期候选、顺序和名称，再读交付物。`--from-index` 复用扫描证据时，命名由当前授权确定。`--report-only` 不生成文件。纯列表或纯雕刻任务拒绝此选项。

## 远端验收

| 场景 | 核对结果 |
| --- | --- |
| FS05 注册的 16 个驱动 | 开关前后 302 个原件、20,641,311 字节逐份相同。287 个加可读名，15 个保留编号。280 份附加裁零产物另验 |
| ext4 单目录 | 9 个文件，跨目录硬链接只使用授权目录的中文别名。大小写、字符替换、80 字节截短各一对同名标题。标点名回退。逐个原件复核 |
| NTFS | 19 条流，2 次跨命名策略索引复用，3 档写入上限，缺口两侧片段保持编号，比较交付字节无增减 |
| 进程中止 | 单线程和并发共 8 个退出点，16 次续跑，每次均对应 19 份精确交付。再次续跑保持文件身份和字节 |
| 记录复核 | 4 类替换名称分别被 `verify` 和 `resume` 拒绝。原检查点和输出不变。覆盖越界、退回默认名、语法有效但与证据不符、复用另一份回执名 |
| 生成器 | 远端 Go 模糊测试 100,000 次，未观察到越界、非法 UTF-8 或非单组件名称 |

在专用 Linux 实验环境执行 `test/portable.py`、`test/fsquality.py`、`scripts/verify-filesystems.sh`，单元用例见 `internal/safefs/readable_test.go` 与 `internal/catalog/naming_test.go`。复测可选 `go test -run '^$' -fuzz '^FuzzReadableName$' -fuzztime 100000x -parallel 2 ./internal/safefs`。

## 仍需验证

这是通用输出层改进。没有 Windows 和 macOS 原生运行证据，未验证原始磁盘、盘符别名、卷边界和目标目录全路径上限。单组件限制不能替代整条路径的系统限制。Unicode 标签便于人读，不能用来确认数据来源或唯一性。保留 `.bin`、编号与目录过滤属于 DRE 的产品取舍，旧工具逐项命名兼容尚待对照。继续按 [E06](CP03-rows.md)、[Linux 设备与续跑](OS01-restart.md) 验收。

参考 Microsoft [文件命名规则](https://learn.microsoft.com/en-us/windows/win32/fileio/naming-a-file)、[路径长度限制](https://learn.microsoft.com/en-us/windows/win32/fileio/maximum-file-path-limitation)、[文件流](https://learn.microsoft.com/en-us/windows/win32/fileio/file-streams)。
