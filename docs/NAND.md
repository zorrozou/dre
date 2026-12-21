# FS07d.1 · 离线闪存页与擦除块

读取离线采集文件时需要知道每页主区和带外区的大小、每个擦除块的页数以及采集报告的来源。用[存储图](STORAGE.md)恢复主区的地址顺序，再把它交给文件系统或雕刻驱动。只有主区时，无法推断实际的带外标签。只拿到已经跳过坏块的导出文件时，原始物理位置也需要采集方另行提供。

## 用法

一个输入可以是纯主区，或重复的「主区、带外区」页对。两个输入按主区、带外区的顺序排列，两个文件的页数必须相同。以下使用交错页，页号和块号均从零开始，物理文件只读。

```json
{
  "members": [{"id":"dump","path":"raw.bin"}],
  "views": [{
    "id":"payload","kind":"nand","inputs":["dump"],
    "nand":{
      "page_size":2048,"spare_size":64,"pages_per_block":32,
      "marks":[
        {"area":"main","index":1,"condition":"corrected","source":"export-log-1"},
        {"area":"block","index":7,"condition":"bad","source":"factory-table-7"}
      ]
    }
  }],
  "target":"payload"
}
```

以上例子至少需要 8 个块。用 `dre plan --storage capture.json --driver jffs2 --include-live --work "$WORK" --output "$OUT"` 生成计划，再按计划 ID 授权。页数须为整块倍数。主区和带外区的大小以字节计，只含主区时省略 `spare_size`。需要连续读取标签时另建 `area: "spare"` 的视图，默认是 `main`。该视图不解释标签内容。

| 采集证据 | 读取与导出 |
| --- | --- |
| 无报告 | `unchecked`，无法声称通过纠错校验 |
| `verified` 或 `corrected` | 分别表示采集方已校验或已纠正。按采集文件现有字节读取，保留报告标识 |
| `uncorrectable` | 该页的指定区域视为缺失，另一区域独立处理 |
| `bad` | 整块保持位置，两个连续视图均记缺失。逐页接口仍可取出可读的标签用于判断来源 |

标记按区域与编号绑定，重复或越界会拒绝计划。在有物理缺口时，校验标记不能覆盖实际读失败。`mapping` 中的 `logical` 对应逻辑位置，`address` 对应输入中的实际字节，`record` 指向该区页首，`condition` 和 `observation` 保留判定与来源。`coverage.corrected` 属于 `direct` 的子集。留存的例外样本有上限，截断后按具体文件或范围查询。

在这些视图之上可再接 [UBI 逻辑卷](UBI.md)，或用 `flash.NewBlocks` 组装带版本选择的自定义地址映射。

## 驱动接入

- [NewPages](../pkg/flash/pages.go) 构造只读视图。`Locate` 给出页、块、块内下标和两个成员坐标。`ReadPage` 分别读取主区和标签，缺失用 nil 表示。`SpareView` 提供标签连续流。输入文件先裁切时，页号从裁切后第一个完整块开始。
- [Choose](../pkg/flash/choose.go) 接受经过格式校验、已确定先后关系的候选。每组限定同一介质代次、卷与逻辑位置。最新代次同序冲突、撤销或无法读取时不向旧版本回退。只有格式证据足以判定为未完成的搬移，才能显式标为 `FailedMove`。选择结果保留所有候选和是否回退。标签未知时应由格式驱动阻止作出完整判断。
- [独立模块示例](../examples/flash/flash_test.go) 用分开的数据与标签证明最新正文不可读时不能拿旧块替代。[NAND 接口资料](https://docs.kernel.org/driver-api/mtdnand.html)、[YAFFS 的标签和块顺序](https://yaffs.net/sites/yaffs.net/files/HowYaffsWorks.pdf)、[UBI 盘面结构](https://github.com/torvalds/linux/blob/master/drivers/mtd/ubi/ubi-media.h)是接口设计输入。硬件 ECC、坏块表识别、YAFFS2 对象解析与实际设备读取均未实现。

## 远端验证

仅在指定的远端实验环境执行。`DRE_REMOTE_LAB=1 scripts/verify-filesystems.sh` 包含 [NAND 端到端用例](../test/nand.py)。所有输入都是合成的普通文件。

1. 同一份 JFFS2 用主区、交错页、双文件三种布局。后两份各缺 1 字节标签。主区逐字节摘要一致，每份交付 17 个对象、18 条路径、7615 字节。首个 2048 字节页带纠正报告，能从文件内容定位到采集偏移。
2. 一个压缩单元内的 256 字节页不可校正。原长 7000 的文件只交付偏移 500 的 8 字节补丁和偏移 6987 的 13 字节显式零段。用坏块覆盖 2048 字节时，后面的独立原件仍位于原地址。
3. 两种带外流恢复跨 67 页的独立 4272 字节原件，第一页主区损坏不影响标签。另有 13 组非法计划、32 轮竞态和 50 万次交错与分离布局随机对照。没有在物理闪存上做过实验。
