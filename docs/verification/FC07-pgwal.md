# FC07e　PostgreSQL 预写日志段

[`pgwal/1`](../../internal/validate/binary/pgwal.go) 在原始输入和文件逻辑流上使用同一个判断过程。用 `--driver pgwal` 扫描原始范围，或在文件系统驱动后加 `--check-stream pgwal`。一次判断一个日志段，保留原始字节，不恢复数据库服务、不重放记录。

## 如何判断边界

针对小端、8 KiB 页、8 字节对齐和单时间线的普通段。只从带长头的第一页起算，识别 PostgreSQL 12～18 对应的七个页标记，核对系统标识非零、页地址、段大小及边界。段大小为 1 MiB 至 1 GiB 的二次幂，实际仍受授权范围、读取预算和 `--max-record` 限制。逐页核对标记、时间线、逻辑地址以及上一条记录剩余长度，每段最多处理 1,048,576 条完整记录。一次只读一页，记录体跨页时分别累加 CRC32C，最后核对记录头、上一条记录位置、对齐填充和切换后的剩余空间。

| 证据 | 结果 |
| --- | --- |
| 范围完整，段内记录连续、逐条 CRC32C 通过，边界无跨段记录 | 已校验。页头和物理边界只有结构依据 |
| 范围完整，至少一条独立记录通过，段首或段尾为跨段记录的一部分 | 结构匹配。只有完全落在段内的记录通过了 CRC32C |
| 已有完整记录，后面有缺块、校验失败、地址冲突、记录上限或授权截止 | 记为部分结果，仅允许显式选择 `--allow-partial` 后交付至最后一条有依据的记录，整件摘要筛选不交付。若段首先接续前段，报告保留该限制 |
| 没有一条完整记录可核对 | 不交付 |

日志段地址和系统标识没有逐条记录校验那样的覆盖。更改段基址高位的实验中，第一条记录的 CRC 仍然相符，到下一页才暴露页地址矛盾。此时保留前 64 字节的片段依据，不认定整段有效。尚未实现相邻段拼接复核、单独短头页、覆盖续写标记、非标准页大小、事务解释或可回放性证明。

参见 [WAL 内部布局](https://www.postgresql.org/docs/18/wal-internals.html)、[页头](https://github.com/postgres/postgres/blob/REL_18_STABLE/src/include/access/xlog_internal.h)、[记录格式](https://github.com/postgres/postgres/blob/REL_18_STABLE/src/include/access/xlogrecord.h) 和 [读取逻辑](https://github.com/postgres/postgres/blob/REL_18_STABLE/src/backend/access/transam/xlogreader.c)。

## 2026-12-28 实验结果

- 指定 Linux amd64 服务器上用 [独立写入脚本](../../test/pgwriter.py) 新建临时 PostgreSQL 18.7 数据库，写入、更新、删除、清理和切换日志。停库后用 [pg_waldump](https://www.postgresql.org/docs/18/pgwaldump.html) 核对记录。开启、关闭数据页校验各产生 6 个 1 MiB 段，12 个均有跨段记录。另一个 16 MiB 段不需跨段依据。共 13 段逐个核对起点、长度和 SHA-256，12 个结构匹配，1 个已校验。数据页校验开关和日志记录校验分开判断。
- 七个版本标记及一个段首接续样本共 8 件，包含记录头跨页、记录体跨多页及紧靠页尾。块对齐、错位和相邻布局每轮 7 个已校验，1 个结构匹配。老版本只使用构造样本，未在各版本的数据库上运行。
- 26 个首部异常和过短样本未交付。另核 21 个部分结果、4 MiB 扫描窗口、范围、选择条件、间断和上限。SquashFS 的整段与截短文件只各交付一次。四成员条带上的 67 段在第 64 项之后中断，重复续跑与直接执行相符。另测读取预算、取消和 20 万次变异。
- [X020](CP03-rows.md) 在 XFS 空闲区放置 1 MiB 原件。DRE 对齐和偏移 73 字节均与原件相符。旧 C 默认入口分别输出 16 MiB 和 4 KiB，旧 Go 默认入口没有同长同摘要交付。正常文件和裁短 1 字节的文件只按逻辑长度交付。

## 复查

在指定服务器运行 [test/pgwal.py](../../test/pgwal.py)，首个参数为 DRE。同版本的 `DRE_RESTART_TEST` 用于中断组。设置 `DRE_PG_BASE` 指向 PostgreSQL 18 程序根目录后运行独立写入组。`go test -run '^$' -fuzz '^FuzzPGWAL$' -fuzztime=200000x -parallel=4 ./internal/validate/binary` 可复查变异。旧程序对照由 [ruleledger.py](../../test/ruleledger.py) 调用。
