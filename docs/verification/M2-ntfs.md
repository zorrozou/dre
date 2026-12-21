# NT01、NT02、QA03 · NTFS 记录与流

2026-12-21。测试提交 [d599f5e](https://github.com/zorrozou/dre/commit/d599f5e)，Git tree `309776c92133f468d85bfa5783fb1b3422ebdd40`。远端 Linux amd64、Go 1.26.8、ntfs-3g 2022.10.3。纯 Go CLI 的 SHA-256 为 `40470892728b47f40486dd31d1f45141739c04f7a1d42e379985c4f4ccd80827`。

仅在指定远端执行 [文件系统实验](M2-ext4.md) 的复现命令。新增 [NTFS 判分器](../../test/ntfs.py) 调用 `--driver ntfs`，独立记录原始字节并逐件复读实物。用 `go test -fuzz=^FuzzMetadata$ -parallel=4 -fuzztime=8s ./internal/fs/ntfs` 在同一主机补做 2,625,489 次元数据变异执行，本轮未报错。次数反映本机本次运行，不是保证。

| 测试 | 验证结果 |
| --- | --- |
| 512 和 4096 字节扇区 | 两组均能正确复原跨更新序列尾的 400 字节驻留数据，分别交付 7 字节 notes 命名流 |
| 引导回退 | 破坏主 MFT 引导记录尾标记后，通过镜像记录找到主表，证据显示 mirror |
| 内核删除 | Linux NTFS3 创建、改名、增加链接、逐步删除。分别恢复 131,083 字节非驻留文件、3 字节驻留文件和空文件。默认没有交付存活文件 |
| 目录与别名 | 仅在明确授权时交付存活文件。两个硬链接保留为一组别名。更换父记录序列后限定目录不再放行。删除目录残留只作线索 |
| 中间簇重新分配 | 判分器用 ntfscluster 单独定位分配位图并在镜像副本中注入冲突。未知簇不读作原件，允许碎片时其余范围与原文一致 |
| 局部坏记录与非对齐切片 | 一个大文件的更新序列校验失败后，两个其他文件仍正确。513 字节偏移卷结果一致 |
| 其他回归 | 基础 94 次 CLI、教学模块、ext 造样、单元、竞态、vet 及五目标构建通过 |

实现依据 [Microsoft 主文件表](https://learn.microsoft.com/en-us/windows/win32/devnotes/master-file-table)、[多扇区保护](https://learn.microsoft.com/en-us/windows/win32/devnotes/multi-sector-header)、[属性与映射对](https://learn.microsoft.com/en-us/windows/win32/devnotes/attribute-record-header) 和 [文件引用序列](https://learn.microsoft.com/en-us/windows/win32/devnotes/file-record-segment-header)。解析器将更新序列替换区间重新指回盘面中的真实字节。负 LCN 增量、稀疏区间、初始化长度和越界反例另见 [单元测试](../../internal/fs/ntfs/record_test.go)。

**限制。** 仅测 Linux 创建的 NTFS 镜像，尚无 Windows 原生删除与设备验收。多记录属性列表、压缩与加密流、完整目录索引、卷影副本、日志和多版本恢复待补。仅有主表镜像不能重建全部记录。目录松弛区不等同于最后名称。原文件曾经占用的簇现在空闲也不能排除中间被覆盖。不得把本轮结果等同于完整 NTFS 支持。
