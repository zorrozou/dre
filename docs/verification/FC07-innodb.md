# FC07f　InnoDB 独立表空间

X019 在已知原件上核对独立表空间的边界与逐页校验。`--driver innodb` 和 `--check-stream innodb` 使用同一个 [innodb/1](../../internal/validate/binary/innodb.go)。支持连续、普通、未压缩、未加密的独立表空间，使用标准 CRC32 模式，页大小 4、8、16、32、64 KiB。引擎只读字节，运行时不需要 MySQL。

## 判定过程

1. 从文件内偏移 24 的空间头类型开始，检查零号页、两处空间标识、页大小标志、总页数和已初始化区间边界。依据总页数计算范围。每次最多读取一页，检查不超过 1,048,576 页，同时受计划中的读取范围、预算和 `--max-record` 限制。
2. 验证空间头、位图和 inode 等位置的页类型。实际存在数据的页要核对空间标识、相对页号和日志序号的尾部。按格式指定的两个不连续区域分别计算 CRC32C 后异或，与页首、页尾两份值比较。校验没有覆盖全部字段，例如空间标识单独核对。
3. 从空间头和后续区描述页读出区状态及页分配位。只有分配信息明确为空闲或尚未初始化时，才接受实际读到的全零页。即使空闲页仍有旧内容也要逐页校验，按文件原样保留。元数据页不能被同时标成空闲。判定完整表空间还要求存在已分配的索引页。
4. 前三页尚未核清时不导出。其后在缺块、身份冲突、校验失败、被分配的页读成全零或越过记录上限时停止。前面已经核清的整页可在 `--allow-partial` 下交付为片段。整件摘要条件不会匹配片段。缺失的字节不作零填充。

检查对象是表空间范围与页级一致性。不能用此结果证明 B 树可遍历、行可见、事务提交或可以直接导入。未覆盖共享表空间、旧校验算法、不同文件中的碎片拼接和仅凭孤立数据页恢复记录。

依据可查 [独立表空间](https://dev.mysql.com/doc/refman/8.4/en/innodb-file-per-table-tablespaces.html)、[页格式](https://github.com/mysql/mysql-server/blob/8.4/storage/innobase/include/fil0types.h)、[空间及区描述符](https://github.com/mysql/mysql-server/blob/8.4/storage/innobase/include/fsp0fsp.h) 和 [页校验范围](https://github.com/mysql/mysql-server/blob/8.4/storage/innobase/buf/checksum.cc)。

## 2026-12-28 实验

- 在指定 Linux amd64 服务器上用 [独立写入脚本](../../test/dbwriter.py) 分别初始化五个 MySQL 8.4 实例。仅用私有 Unix 套接字和新建临时目录，写入空表、小表、含二级索引及更新与删除的多页表，以及包含大字段的表。正常关闭后使用 [innochecksum](https://dev.mysql.com/doc/refman/8.4/en/innochecksum.html) 严格 CRC32 模式和 `ibd2sdi` 检查。
- 首批 20 件独立原件共 25,731,072 字节。10 件构造原件共 2,158,592 字节。两组分别以对齐、错位和紧邻布局复核，逐一核对位置、长度和摘要。写入器的内部空间分配可能随版本变化，重跑时使用当次原件。
- 26 个矛盾或缺少必要依据的样本不交付。14 个部分结果分别复核默认、允许片段和整件摘要条件，另核 6 处早期缺失、4 MiB 窗口及授权范围。4,352 页样本覆盖第二个区描述页，改变分配标记并重算校验后仍要停止。另测 SquashFS 两个逻辑文件、四成员 145 件中断与重复续跑、读取预算、取消及 20 万次变异。
- XFS 空闲区放置 147,456 字节原件。对齐时旧 C 和 DRE 均同长同摘要。偏移 73 字节时旧 C 产物为 118,784 字节，DRE 与原件相符。旧 Go 默认入口两次均无同长同摘要交付。在用文件和缩短 1 字节的文件只按各自逻辑长度交付。

在指定服务器运行 [test/innodb.py](../../test/innodb.py)，首个参数为同版本 DRE。`DRE_RESTART_TEST` 指定测试程序启用后续区描述页与重启组。将 `DRE_MYSQL_BASE` 指向隔离的 MySQL 8.4 程序目录后重跑独立组，并运行 `test/binlog.py` 复核相同写入器的原有日志试验。变异可用 `go test -run '^$' -fuzz '^FuzzInnoDB$' -fuzztime=200000x -parallel=4 ./internal/validate/binary` 复查。
