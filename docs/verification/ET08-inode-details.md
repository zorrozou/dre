# ET08i · ext4 授权查看所有者、时间与块计量

收到一个已删除文件编号时，经办人通常先核对分配状态，再决定是否需要知道所有者、变更时间或占用空间。[基础检查](ET08-inodes.md) 默认不披露 UID 和 GID。若确有需要，创建独立的详情计划。

```sh
dre plan --driver ext4 --source disk.img --work work --inspect-inode 14 --inode-details > detail.json
dre run --plan detail.json --approve "$DETAIL_ID"
dre query --work work --job "$DETAIL_ID"
```

`DETAIL_ID` 取自核对后的计划 `id`。在用记录仍需 `--include-live`。Go 调用在 `Request.InspectInodes` 非空时同时置 `Request.InodeDetails`。只查看卷几何、列目录、查看分配和导出都不能混入该选项。详情进入授权摘要 `+inode-details/1`，不修改原有基础检查的字段。工作区和报告含可关联个人的信息，需限定读取范围。

## 判读 `observations[].fields.details`

- 对照卷的创建系统。当前仅解析 Linux 布局。扩展字段的终点取 128 加本条记录的 `extra_size`，即使磁盘槽位更长也不能越界解释。创建时间、版本高字和项目号只有完整落入有效区才报告。`project_raw` 为原始值，不能仅凭这个值推断配额已启用。属性块只报告编号，不读取目标。
- 时间保留低字、可选扩展字和纪元秒。`state=seconds` 表示无扩展字，不虚构纳秒精度。`nanoseconds` 表示纳秒有效，包括零。`invalid_fraction` 保留原始字段、不给纳秒值，检查状态标记部分完成。`dtime_raw` 仍单列，不能据此认定删除时刻。
- `usage.count` 按卷特性确定高位。`sector_512` 每单位 512 字节，`filesystem_block` 使用本卷块长。`usage.bytes` 用十进制字符串传递，避免大整数在按浮点读 JSON 的客户端丢失精度。记录要求大文件单位但卷不支持时，`usage_state=feature_conflict` 且不报告换算值。此数反映记录中的占用计量，与文件逻辑大小、目前可导出字节数不同。
- `checksum_raw` 只在有存储且记录通过校验时出现。工作区离线校验会比对已存时间与低字及扩展字、有效长度与可选字段、单位和算术关系。不能借此重新证明所有权、实际日期或文件完整性。

## 指定测试服务器的合成实验

[用例](../../test/inode_details.py) 复用基础检查的 9 张镜像，覆盖 1、2、4 KiB 块，256 与 512 字节记录，有、无校验。独立试验另接旧工具 JSON，对照 UID、GID、属性块、适用的校验字段、扩展终点、块计量和时间。日常验收使用独立字节解释和固定结果关系，不需要额外旧程序。

| 项目 | 结果 |
| --- | --- |
| 正常记录 | 99 条，其中 18 条已删。访问、变更、修改及创建时间共 396 项。基础与详情计划各读 73,536 字节，均无文件交付 |
| 在用授权 | 关闭后 9 卷共 18 条保留详情，已分配记录无字段。每组基本计划与详情计划双向授权互拒 |
| 扩展边界 | 从 0 到 32 字节以 4 字节递增，共 9 档。在未启用位置保留非零值，不得当成有效字段。覆盖负秒值、四种纪元与 999,999,999 纳秒 |
| 异常 | 3 种额外块计量组合、4 个超界纳秒样本。冲突项降级，其他可核对字段保留 |
| 工作区 | 5 个不兼容计划被拒绝，14 份重算摘要的错误报告均无法查询和续跑。原报告可继续 |

该批计划只检查指定编号，和 ET08h 包含空槽、保留对象与越界编号的读取合计不能直接比较。另用 [Go 单元用例](../../internal/fs/ext4/inode_details_test.go) 核对 128 字节记录、48 位计数与 64 KiB 单位的上界。未宣称整卷存在如此规模的实物文件。E07 继续核对映射槽和无几何上下文的诊断。

依据为 [Linux 的 ext4 记录说明](https://docs.kernel.org/filesystems/ext4/inodes.html)、[卷特性](https://docs.kernel.org/filesystems/ext4/super.html) 与 [Linux v6.12 的块计量代码](https://github.com/torvalds/linux/blob/v6.12/fs/ext4/inode.c#L4321-L4340)。
