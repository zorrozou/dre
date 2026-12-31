# FC03j　按扇区链恢复复合文档

旧版表格、文字和演示文档可能使用同一种 CFB 容器。只凭开头 8 字节无法确定内容类型，也不知道文件在哪里结束。先找出一个有分配表和目录支持的范围，后续再验证其中的工作簿或其他业务流。

`cfb/2` 增加[工作簿检查](FC03-biff.md)。本页保留第一版容器范围和独立复读结果。

## 调用和判读

在已授权的只读镜像上建计划。工作目录、计划及输出都放在独立存储上。批准时使用计划中显示的 ID。

```sh
"$DRE" plan --source "$IMAGE" --work "$WORK" --output "$OUT" \
  --driver cfb --save-index > "$LAB/plan.json"
"$DRE" run --plan "$LAB/plan.json" --approve "$PLAN_ID"
"$DRE" query --work "$WORK" --job "$PLAN_ID" --summary
"$DRE" explain --work "$WORK" --job "$PLAN_ID" --candidate "$CANDIDATE_ID"
```

需要核对已有文件系统映射的内容时，在对应驱动的计划中使用 `--check-stream cfb`。这样可检查文件系统已拼接的逻辑流，不产生第二份交付。以上两种方式都需显式指定。

- `cfb/1` 仅给出容器级证据。结构吻合时标记 `structured`，记录版本、扇区大小、数据流和短流数。最后一个已分配扇区决定可论证的最小结束位置。不读取后继内容来猜测尾部空闲区，也不能证明历史文件没有额外尾空闲区。
- 通过原件摘要筛选可核对已知内容。文件内部可以包含未解释的数据和填充字节，尤其要按原文件的数据权限保管。签名、宏、图表、公式与正文均未证实。请隔离查阅并禁用宏，避免直接运行恢复结果。
- 只有头部或分配关系矛盾时不给出完整长度。元数据缺口不推断为零。容器边界已知而内容缺失时，默认不交付。单独授权 `--allow-partial` 后只交付可读片段，不能凭这些片段认定原表格完整。

## 校验路径

1. [容器头](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-cfb/05060311-bfce-4b12-874d-71fd4ce63aea)决定版本和扇区大小。支持 V3 的 512 字节扇区和 V4 的 4 KiB 扇区。预筛读取 76 字节，[检查器](../../internal/validate/cfb/check.go)再核对完整头部。
2. [分配代码](../../internal/validate/cfb/allocation.go)先枚举[扩展表](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-cfb/0afa4e43-b18f-432a-9917-4f276eca7a73)，检查页数、尾指针与[FAT](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-cfb/30e1013a-a0ff-4404-9ccf-d75d835ff404)自标识。所有元数据、根短流与普通流共用一张扇区占用表。短流另查 64 字节单元。重复、循环、提前截断、额外尾链及孤立分配均不能通过。
3. [目录代码](../../internal/validate/cfb/directory.go)从唯一的根出发核对[目录项](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-cfb/60fe8611-66c3-496b-b70d-a504c94c9ace)和[兄弟树](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-cfb/d30e462c-5f8a-435b-9c4c-cc0b9ea89956)的可达性、长度顺序、重名、颜色及父子关系。名称使用 Go 的单字符大写映射，校验 UTF-16 代理对，不承诺兼容所有旧版名称排序表。目录名不用作输出路径。

当前范围只接受内部连续占满的分配空间，逻辑流可以倒序、分散。单个容器小于 2 GiB，FAT 表项和短扇区各至多 1,048,576 个，目录至多 32,768 项，合并树深度至多 128。还受授权读取区、单条记录与总读量限制。未覆盖范围锁扇区、内部未用扇区、空容器、任意磁盘碎片重组或损坏表的推测性修补。无结果不能推断原文件不存在。

## 远端实验

[构造与复读](../../test/cfb.py)在文件前加 77 个无关字节，后加 8,197 个字节。小样本使用 17 字节窗口。先逐字节比较实际交付与原件，再用 olefile 0.47 独立读取全部已知流。

| 原件 | 确认的范围长度（字节） | FAT 页 | 扩展页 |
| --- | ---: | ---: | ---: |
| V3，倒序普通流及交错短流 | 7,168 | 1 | 0 |
| V4，同一层级 | 28,672 | 1 | 0 |
| V4，嵌套存储目录 | 28,672 | 1 | 0 |
| V3，首个扩展页 | 7,480,832 | 115 | 1 |
| V3，两个相连的扩展页 | 15,732,736 | 241 | 2 |

另用 xlwt 1.3.0 写出两份双工作表文件，长度为 5,632 和 58,880 字节。xlrd 2.0.2 分别在原件和交付件上核对表名、行数及全部 6 和 1,800 个非空单元格。该复读是独立实验，未提升引擎的容器评级。

- 51 个损坏样本和 4 处双扩展页异常均无交付。另核对 3 个筛选或范围拒绝、6 个元数据缺口及 4 次内容缺口处理。
- ISO 9660 的三个区段按物理块 38、25、45 排列，逻辑检查命中一次，输出仅一份。两份相邻容器逐一比较直接恢复和索引选择，拒绝改变读取条件的复用。
- 四盘条带从偏移 513 开始，分别在创建、写入、发布、完成时退出。每次两次续跑均与连续执行一致，原始分片未改变。另通过[单元测试](../../internal/validate/cfb/check_test.go)、竞态检查和 100,000 次模糊测试。

```sh
export DRE_REMOTE_LAB=1
CGO_ENABLED=0 go build -trimpath -o "$LAB/dre" ./cmd/dre
CGO_ENABLED=0 go test -c -o "$LAB/restart" ./pkg/dre
python3 test/cfb.py "$LAB/dre"
DRE_RESTART_TEST="$LAB/restart" DRE_SHEETS=1 python3 test/cfb.py "$LAB/dre"
go test -race ./internal/validate/cfb ./pkg/filecheck
go test -run '^$' -fuzz '^FuzzCFB$' -fuzztime=100000x -parallel=2 ./internal/validate/cfb
```

扩展复读所需的三个 Python 库只用于实验。基础用例只依赖 Python 标准库，运行 DRE 无需安装它们。
