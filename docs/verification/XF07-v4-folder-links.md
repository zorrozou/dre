# XF07z　保留超大目录下有依据的中间层

目录下有 35,000 个普通文件和两个子目录。两个子目录内都曾有 `invoice-007.csv` 和 `invoice-016.csv`。因为普通文件太多，旧版为了保留删除线索，整批省略这一级中的现存名字。即使两个子目录还在，也只能根据编号分组。现在可以只保留这两个经过双向核对的目录名。

## 如何查找

```sh
dre plan --source "$IMAGE" --work "$WORK" --output "$OUT" \
  --driver xfs --method v4-owners --inspect-directories --include-live > "$PLAN"
dre run --plan "$PLAN" --approve "$JOB"
dre query --work "$WORK" --job "$JOB" --directory-tree --hint-state deleted
dre query --work "$WORK" --job "$JOB" --directory-tree --hint-under "$PARENT" \
  --hint-name invoice-007.csv --hint-chain rooted
```

`JOB` 为核准的计划编号。输出和工作区要与源隔离。只有在允许采集现存名称时才使用 `--include-live`。去掉它会保留编号和可用的删除线索，不显示这批现存的目录名。计划、范围和授权一同变化。升级到 `xfs/68` 后重建对应的计划及索引，别让旧二进制与新版交叉续跑。

在结果中分别检查 [路径及父编号](RU04-diagnostic-subtree.md)、`entry_refs`、原始字节、目标的当前状态以及判定依据。V4 缺少元数据 CRC。当前目录关系可能与删除时不同，编号可能被重用。这些诊断结果仍为 `partial`，不读取或导出文件正文。

## 哪些目录名可以保留

1. [原有上限](XF07-v4-depth.md)仍然生效。只有需要省略超大目录的现存列表时，才尝试补充目录关系。已核对的普通目录仍使用原路径。
2. 从完整归属扫描已经发现的目录对象中取交集。保留[大目录](../../internal/fs/xfs/v4_leaf.go)里通过索引、物理槽、名称和页边界检查的候选。不会为一个新名字额外读取目标 inode。源目录必须完整经过原有检查。
3. 只有目标目录的独立目录页也存在、活动且父编号相符时，才记录[父子关系](../../internal/fs/xfs/v4_folder_links.go)。不接受不同名字争用目标、错误类型、指向根或当前其他已记录的链接。未使用区中的残留记录仍按旧名规则单独核实。
4. 保留原来的页、删除线索和其他普通记录。新增关系按原始页和物理偏移排序。只有新增项整批都能放进计划剩余额度及 10 MiB 的序列化报告时才补入，不能放下时维持原本的省略记录。原始记录本身超限仍会失败。检查 `issues` 与 `suppressed_names`，并非列举了全部现存文件。

另见[小块卷的高碎片间接映射](XF07-v4-small-maps.md)，对照 1、2 KiB 文件系统块、4 KiB 目录页。

## 同卷实测

[实验脚本](../../test/xfs_v4_folder_links.py)使用 Linux 制作两个 387 MiB 的 V4 卷，文件系统块大小均为 4 KiB。造样时保存名称和编号，删除后用 `xfs_db` 核对 35,000 个普通文件、两个子目录及它们的剩余文件，向 DRE 标明内部日志不可读。对照 `xfs/67` 和 `xfs/68`。

| 扇区 | 只采删除线索的读取字节 | 包括现存名称的读取字节 | 包括现存名称时的观察总数 | 有中间目录名的删除线索 |
| ---: | ---: | ---: | ---: | ---: |
| 512 B | 10,423,696 | 10,428,196 | 49 → 51 | 0 → 4 |
| 4 KiB | 19,640,720 | 19,645,220 | 49 → 51 | 0 → 4 |

每列读量在两个驱动版本间相同。每个卷都有四条可查的旧名。没有授权现存名称时两版的原始目录页和四条记录完全一致。授权后，新版补出 `catalog/north` 和 `catalog/south` 的两条目录关系。两组同名文件的编号都与删除前记录相符，新增行的物理位置和名字节逐个核对。仍省略 35,000 个现存普通文件名，交付文件数量为零。

同一组还核对两个名称指向同一子目录、错误类型、子目录父编号改变、上级数据页缺失一个字节，以及四种容量边界。四盘条带起点偏移 513 字节，在创建和结束两处中断，各续跑两次。逐次复核报告一致，输出目录为空。

```sh
CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestV4Folder' ./internal/fs/xfs
CGO_ENABLED=0 go test -c -o "$LAB/restart" ./pkg/dre
DRE_RESTART_TEST="$LAB/restart" python3 test/xfs_v4_folder_links.py "$LAB/dre"
go test ./internal/fs/xfs -run '^$' -fuzz '^FuzzV4FolderLinks$' -fuzztime=100000x -parallel 3
```

可在 Python 命令最后附加前版二进制路径。另用[单元和随机测试](../../internal/fs/xfs/v4_folder_links_test.go)检查 13 个拒绝条件、补充记录是否整批生效、冲突顺序、取消和 10 万次随机输入。20.8 万个普通文件的大目录对照仍只有 28 条符合条件的旧名，4 条冲突线索继续省略。
