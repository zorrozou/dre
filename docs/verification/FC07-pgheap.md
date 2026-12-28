# FC07d　PostgreSQL 堆页

X021 的计量单位是单个 8 KiB 数据页。`--driver pgheap` 用于扫描原始范围，`--check-stream pgheap` 检查文件系统提供的逻辑字节，两者调用 `pgheap/1`。相邻的页可能来自不同的表。各页单独列出起点、长度、证据与输出摘要，不按物理顺序合并成表。

## 判断依据

当前覆盖小端、8 字节对齐、版本 4 的 8 KiB 普通堆页。先找偏移 16 的特殊区和版本字段，再核对标志位、行指针区、自由区和数据区。检查空闲、正常、重定向和已失效四种行指针。要求有正常元组，且存储范围互不重叠。逐个检查元组头长度、列数、空值位图及旧式对象号所需的空间。校验不输出行值。

1. 页校验值为零时，最多标记为结构匹配。无法仅凭零值确认数据库当时的设置。
2. 页校验值非零时，从元组位置标识中取行号与当前槽相同的块号作为候选。计算页校验值时在计算路径中将校验字段按零处理，输入保持不变。只有一个不同的候选块号使结果相符时才标为已校验。物理盘偏移不能提供表内块号。
3. 没有可用块号、多个块号均相符、页不完整、结构或校验不符时不交付。后面有完整页仍独立判断。本轮未实现多页拼表、索引恢复、行可见性判断、外部大字段拼装或事务恢复。16 位页校验也不能证明表归属和真实性。

格式参考 [PostgreSQL 页布局](https://www.postgresql.org/docs/18/storage-page-layout.html)、[行指针](https://github.com/postgres/postgres/blob/REL_18_STABLE/src/include/storage/itemid.h)、[元组定义](https://github.com/postgres/postgres/blob/REL_18_STABLE/src/include/access/htup_details.h) 和 [页校验参数](https://github.com/postgres/postgres/blob/REL_18_STABLE/src/include/storage/checksum_impl.h)。

## 对照结果

2026-12-28，指定 Linux amd64 实验环境。仅用隔离的新建数据库，关闭 TCP，Unix 套接字仅同一用户可用。写入固定合成记录，执行更新、删除和清理，正常停止后读取独立原件。开启页校验时再用 [pg_checksums](https://www.postgresql.org/docs/18/app-pgchecksums.html) 核查整个临时库。

| 输入 | DRE 结果 |
| --- | --- |
| PostgreSQL 18.7，4 个表，页校验开启 | 332 页全部已校验，位置、长度和摘要逐页相符。22 个主键索引页未交付 |
| 同一组操作，页校验关闭 | 332 页均仅标结构匹配，逐页相符。22 个主键索引页未交付 |
| 10 个构造原件 | 含跨 16 位块号、重定向、空值及 1,600 列，分别测试对齐、错位、紧邻三种布局。每轮 5 页已校验，5 页结构匹配 |
| 42 个异常页 | 覆盖边界、重叠、重定向、列数、头长、正文变化与块号。对结构类变体重新计算校验值后仍要拒绝。另核 8 处缺口、5 处截断、4 MiB 窗口边缘和中间页缺失 |
| 逻辑流和断点 | SquashFS 内两页和一个裁短尾部按等级分列，只交付原文件一次。四成员条带上 145 页中断、续跑、重复续跑与直接运行一致。另测取消、预算和 20 万次变异 |
| [XFS 双入口](FC07-xfs.md) | 在空闲区放一页。DRE 块对齐和偏移 73 字节时均交付原始 8,192 字节。旧 C 默认产物分别为 16,777,216 与 12,288 字节，均含原件。旧 Go 默认无同长同摘要产物。在用和裁短文件按逻辑长度交付，不另外导出物理副本 |

## 复查

在指定实验服务器运行 [pgpages.py](../../test/pgpages.py)，参数为同版 DRE。可通过 `DRE_RESTART_TEST` 指定中断测试程序。独立写入组需将 `DRE_PG_BASE` 指向 PostgreSQL 18 的程序根目录，脚本调用 [pgwriter.py](../../test/pgwriter.py) 创建两份临时库，不接收外部 SQL 或已有库目录。运行 `go test -run '^$' -fuzz '^FuzzPGHeap$' -fuzztime=200000x -parallel=4 ./internal/validate/binary` 复查变异。两种旧入口的逐项对照在 [ruleledger.py](../../test/ruleledger.py) 内。
