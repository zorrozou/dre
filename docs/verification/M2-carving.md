# M2 · 格式驱动与 gzip

[代码 d6cf1d2](https://github.com/zorrozou/dre/commit/d6cf1d2) · 2026-12-21，Git tree `a86ebe764a6908af56848dfcfedc94bea81d926d`。远端 Linux amd64，Go 1.26.8、Python 3.14.4。按 [M1](M1.md) 的两套样本命令运行。Linux amd64 可执行文件 SHA-256 为 `f5bb38d52ba5e808c7e9ee111a6abce872e006b9d7458f2644d4beb9f1a266e6`。

- RU02 开始支持显式选择格式。注册表把格式签名与校验器关联。规范化的驱动列表和预算进入计划，顺序变化不改变 ID。暂不提供运行时二进制插件。
- VL02 使用 [RFC 1952](https://www.rfc-editor.org/rfc/rfc1952) 和 [Go gzip.Reader.Multistream](https://pkg.go.dev/compress/gzip#Reader.Multistream) 的单成员语义。输入视图分别记消费位置和预读范围。压缩成员必须读到校验完成，尾部余量不计入成员。相邻成员分别交付，输出为压缩原件。解压只用于验证。单成员默认最多允许 256 MiB 解压量。
- FC02 批次扫描两种格式，按标记首字节归属处理接缝，丢失区间阻断签名，支持独立范围。多分片并发与汇总仍待测。

## 验证

| 组别 | 通过证据 |
| --- | --- |
| 独立 gzip CLI | [Python](../../test/acceptance.py) 生成相邻、坏 CRC、截断、缺口、解压限额、目录限制、授权子范围、夹杂 Lucene 八种输入。每种 1、3、4096 字节三个窗口，共 24 次。与预期压缩件摘要吻合 |
| 校验器 | [Go](../../internal/validate/gzip/check_test.go) 覆盖空流、尾零、保留位、校验、长度、前后缺口、双重预算、取消、截断以及两段逆序物理映射 |
| 注册与恢复 | [Go](../../internal/engine/driver_test.go) 覆盖 4 MiB 接缝、双格式独立与组合、未知或重复驱动拒绝、重放不重复 |
| 既有范围 | M1 两套样本共 70 次通过，vet、竞态与原五目标纯 Go 编译通过。仅 Linux amd64 实机运行 |

算法标识变更为 `carve/3`。不跨算法版本复用旧断点。原计划须配原提交运行。未完成任意文件格式、原工具全量回归或大盘吞吐验证。
