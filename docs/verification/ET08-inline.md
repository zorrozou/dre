# ET08f · ext4 内联目录与残留名字节

`--driver ext4 --inspect-directories` 现在识别活动目录 inode 中的两段记录，不用为此新增命令。查看目录树、页号和原始名字节见 [ET08d](ET08-directories.md)。诊断算法改为 `+directory/2`，旧诊断报告仍可查询，新扫描需创建新计划。普通文件恢复的版本号在本项不变。

## 使用证据

- `directories.pages` 的 `inline` 表示 `i_block` 中父编号之后的 56 字节，`inline-extra` 表示 inode 体内 `system.data` 的本地值。每段各自有精确偏移和长度，`inode_record` 指向完整 inode。`owner`、`parent` 和 `generation` 逐段可查。
- 只有来自已分配、代次明确的活动目录记录才解析。父编号与遍历来源、卷特性、大小、属性目录、段界和名称不能矛盾。两段都检查完后再追加到目录报告。记录不能跨段。元数据校验开启时 `passed` 指包含该段的 inode 通过校验，未开启时标 `unavailable`。目录项没有另做独立校验。
- 仍需 `--include-live` 才显示指向在用目标的名字。`row` 表示当前行，`slack` 表示有效行填充区内符合基本结构的残留。残留不能证明旧目标的代次或正文。识别出名字不会改变交付授权。目录检查不生成文件或普通恢复候选。
- 报告检查同时约束同一 inode 的两段、共用表块的多个 inode、整块目录与日志位置。树形视图可以回查原始条目，不把两个区域重复算成两个目录。

## 指定 Linux 服务器上的实测

`test/create-directory.sh` 在独立挂载环境造样，按内核记录的 inode、父编号与名字节建真值。`test/dirinline.py` 独立读取组描述符和 inode 体，核对页位置、原始字节与当前目标。共 1、2、4 KiB 三档块长，每档使用 256 / 512 字节有校验的 inode 和 256 字节无元数据校验的 inode。

| 对照对象 | 结果 |
| --- | --- |
| 9 张删除后的原生镜像 | 每张 11 个已知名字中，9 个仍在，含 8 个内联位置和上层目录的 1 条名称。三段合计 27 个区域，72 条内联记录逐个与原始字节一致。覆盖硬链接、中文和非 UTF-8 名 |
| 真实删除位置 | 每张两个 12 字节旧位置均已清零，18 个名字不能从这些位置找回。未将其计入恢复 |
| 独立合成阳性对照 | 在副本的两段填充区各放回一个完整的已知旧条目。不启用在用目标时，仅返回对应的两个残留，合计 18 条。此结果不表示原生删除后的找回率 |
| 冻结旧入口 | 同批镜像使用与 [ET08d](ET08-directories.md) 相同摘要的 `dir_reconstruct`。按原有输出解析与三元组比对，旧输出没有上述对应项。另用 9 张普通目录对照，每张都有 7 个旧文件映射通过同一解析流程核实，DRE 全部包含。仅描述此次输出，不能推断所有版本 |
| 损坏和缺口 | 共 12 例。校验错误、父编号冲突、跨段、重复名字、属性边界、非本地值、缺一字节等均保留完好的根目录，不输出有问题的内联目录记录 |
| 其他对照 | 513 字节错位和四成员条带与直接读取一致。另核对目录日志、名称过滤、续跑与预算终止。报告结构单测拒绝 17 类不一致，目录页解析模糊测试 100,000 次未观察到失败 |

仍未覆盖已释放的整个内联目录 inode 的历史版本重建。单独比对 inode 字段和卷几何，继续见 [E07](CP03-rows.md)。依据 Linux 内核文档 [内联存储](https://docs.kernel.org/filesystems/ext4/inlinedata.html)、[扩展属性](https://www.kernel.org/doc/html/latest/filesystems/ext4/attributes.html)、[卷特性](https://docs.kernel.org/filesystems/ext4/super.html) 和 [目录项](https://www.kernel.org/doc/html/latest/filesystems/ext4/directory.html)。
