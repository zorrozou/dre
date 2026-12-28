# 叠加目录及镜像层

一个文件名可以由上层提供元数据，同时从下层读取文件内容。恢复任务要分别回答目录名是否可见、谁保存属性、哪些来源存有正文。每个回答绑定同一批已授权的独立视图。直接读取下层盘面找回某个旧对象与交付合并后的目录是两种任务。

## OV01a　公共接口

[第六个仓库外示例](../examples/overlay/overlay_test.go) 展示从 `config` 的上层元数据定位下层四个正文原字节，再通过 `fsdriver.Volume.MapObject` 读取。参阅[适配器](../pkg/namespace/adapters.go)、[目录合并](../pkg/namespace/layers.go)、[正文绑定](../pkg/namespace/bind.go)。

1. 从已授权的单层来源枚举完整目录，记录 `namespace.Node`。路径为规范相对名，使用 `.` 表示根。中间目录均需列出。名字对应层内的版本化 `fsdriver.Key`。符号链接和特种对象只能遮挡旧名，绝不打开。
2. Linux 目录使用 `namespace.Overlay(ctx, id, nodes, userXattr)`。必须根据已知配置选择 trusted 或 user 命名空间。OCI 层使用 `namespace.OCI(ctx, id, nodes)`。将层清单按最高优先级在前的顺序组织。OCI 镜像清单的常规基础层在前顺序需要先翻转。
3. 调用 `namespace.ComposeContext` 得到每个原始名字的可见性、元数据引用和正文引用。没有完整来源的层显式标记 `Missing`。不得把解析失败的上层当作空目录。
4. 准备 `map[namespace.Reference]fsdriver.Object`。键含层 ID 和原始对象键，文件区间均指向总授权内的成员。`namespace.Bind` 重建合并路径并绑定内容。不会继承底层凭自身目录记录获得的导出资格。
5. 仍由作业统一核对物理范围、目录限定、文件大小、交付和回执。只被遮蔽或来源未知的对象保留证据，不交付正文。不同层的同号 inode 不能合并，同层同对象的多个名字仍保留。

| 场景 | 处理 |
| --- | --- |
| Linux 字符设备 0:0，或零长文件带 overlay.whiteout | 标记自身及下层同名对象都不出现在合并目录 |
| 目录 overlay.opaque 为 y | 屏蔽低优先级子项，当前层新孩子保留 |
| 目录 overlay.opaque 为 x | 提示有扩展属性白化项，其余下层仍可见 |
| 受信配置仅复制元数据 | 同路径向下寻找可证明的正文来源。遇缺层、遮蔽、大小不符或硬链接别名指向不同提供者，保留未决信息 |
| OCI 的 `.wh.name` 和 `.wh..wh..opq` | 前者删除下层一项，后者遮住下层同目录内容。同一层重新创建的文件和目录不会被错误删除。两类名字在原生目录中按字面处理 |
| 已知两个可信目录的改名 | 需显式启用并核对来源身份，详见 OV02 |
| 文件数据重定向、数据专用层、带 verity 摘要的 metacopy | 暂未支持。禁止沿任意宿主路径取数或把无从核实的正文当作当前内容 |

### 证据与限制

2026-12-21 在指定 Linux amd64 远端对 `d3a9c45` 执行以下命令。两组竞态测试、六个外部示例、全包单元测试与静态检查通过。此阶段输入是已解码的目录和对象，不包含磁盘扩展属性提取和归档解析。

```sh
go test -race ./pkg/namespace ./examples/overlay
DRE_REMOTE_LAB=1 scripts/verify-driver.sh
go test ./...
go vet ./...
```

[反例](../pkg/namespace/adapters_test.go) 涵盖同一 `.wh.report` 名字两种语义、两种 xattr 前缀、同层替换前后顺序、根和子目录遮蔽、空标记、逃逸、重复名字、缺层和来源冲突。目录合并限 128 层、合计 100000 项、每路径 4096 字节、同对象最多 1024 个名字。调用方必须提供可信层顺序和完整目录。格式依据见 [Linux OverlayFS](https://docs.kernel.org/filesystems/overlayfs.html) 与 [OCI Layer](https://github.com/opencontainers/image-spec/blob/main/layer.md)。

## OV01b　从卸载后的 ext4 镜像恢复 OverlayFS

`ead5d96` 已将 `overlay` 注册为需要显式选择的文件系统驱动。仅适用已知层顺序、已知根和已授权镜像。当前流程读取文件中保留的目录记录，执行时不需要 OverlayFS 内核模块或 root 权限。下面的两个文件都由操作者准备。清单内根名为镜像内相对目录，不能写宿主路径。最高优先级的上层排在第一位。

### 对同一 ext4 镜像里的两个目录进行合并

`layers.json` 为可读、长度至多 64 KiB 的普通文件。`mode` 取 `trusted` 或 `user`，后者用于按 userxattr 挂载的配置。配置与实际 overlay 属性命名空间冲突时拒绝将该层视为空层。同一成员上的根目录必须互不包含。不同成员各自用 `.` 可选择各自文件系统根。

```json
{
  "format":"dre-overlay/1",
  "mode":"trusted",
  "layers":[
    {"id":"rw","member":"disk","root":"upper"},
    {"id":"base","member":"disk","root":"base"}
  ]
}
```

`storage.json` 按[独立成员接口](STORAGE.md)授权。主视图是层顺序清单，`disk` 指向作为底盘的普通镜像文件。添加成员时要在两处清单中给出相同的绑定名。下例中实际的后台工作目录从未作为恢复层。

```json
{
  "members":[
    {"id":"order","path":"layers.json"},
    {"id":"backing","role":"ext4","path":"disk.img"}
  ],
  "views":[],
  "target":"order",
  "attachments":[{"id":"disk","role":"ext4","view":"backing"}]
}
```

```sh
dre plan --storage storage.json --work "$WORK" --output "$OUT" \
  --driver overlay --include-live --directory cfg
```

使用通用计划批准、执行、查询和断点流程。报告中的 `file.metadata_layer` 为上层属性来源，`file.data_layer` 为正文提供者，`content` 记录底盘物理区间。隐藏、缺层或找不到可靠正文的对象保留为 `withheld`，即使允许分片也不能交付。合并视图中包含这类未决对象时整单会显示 `partial`。查找旧层被删除标记覆盖的原件时，另按底层镜像和已批准目录调用相应的单卷驱动。

### 证据与边界

- [驱动](../internal/fs/overlay/driver.go)将输入清单、层级和成员纳入同一作业。未知字段、重复键、超过 128 层、重复 ID、重叠根和未声明成员拒绝进入扫描。不按 JSON 所称路径访问宿主。
- [ext4 目录读取](../internal/fs/ext4/layer.go)核实分配、inode 校验、目录块校验、父子关系和类型，包括字符设备。当前要求具有元数据校验和文件类型的普通目录块。尚不解析散列索引目录、内联目录、外置属性值 inode 和加密目录。没有完整目录的层保持缺失状态。
- [扩展属性](../internal/fs/ext4/attributes.go)区分 inode 内属性与外置块的相对起点，校验外置块的分配、块号和 CRC32C。数据结构见 [ext4 扩展属性](https://docs.kernel.org/filesystems/ext4/attributes.html)及[内核校验过程](https://codebrowser.dev/linux/linux/fs/ext4/xattr.c.html#132)。
- 仅在受信配置中，若 metacopy 携带可解析的下层 [origin 记录](https://codebrowser.dev/linux/linux/fs/overlayfs/overlayfs.h.html#108)，先比较目标的卷 UUID、inode 和代次。已测 [FILEID_INO32_GEN](https://codebrowser.dev/linux/linux/include/linux/exportfs.h.html#36)。不会用句柄打开外部对象。没有来源句柄时，仅按已知层清单、同名可见性及长度约束处理，不能证明下层从未改变。上层根的 [overlay.uuid](https://codebrowser.dev/linux/linux/fs/overlayfs/util.c.html#794) 不充当下层卷号。

2026-12-21 在指定的非特权远端执行 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 python3 test/overlay.py ./dre`。造样阶段才在私有挂载命名空间内使用一个新建的 64 MiB 普通文件。先由 Linux 原生 OverlayFS 枚举合并视图并计算各文件 SHA-256，卸载后由 DRE 做盲读对照。见[造样](../test/create-overlay-image.sh)与[核对](../test/overlay.py)。

| 场景 | 结果 |
| --- | --- |
| 删除白化、同名替换、重建目录、权限变化、别名和符号链接遮挡 | 与内核的 9 个可见普通文件名及正文摘要完全相同，导出 8 件。5 项被遮蔽的下层记录没有输出。`.wh.literal` 作为普通文件保留 |
| 仅更改 `cfg/mode` 权限，扩展属性溢出 inode | 32771 字节来自 base，属性来自 rw。上层稀疏占位内容未被交付 |
| 使用 debugfs 改写下层 inode 代次并更新校验，路径和大小保持原值 | 不再交付该 metacopy 结果。其余 7 件仍与内核原始摘要一致 |
| 上层外置属性块缺失 1 字节，或明确声明上层缺失 | 不交付任何下层正文。不存在把上层读取失败当作空上层的情况 |
| 按目录限定、错误授权、断点续跑、源文件一致性 | `cfg` 与 `tree` 分别核验，交付摘要及重放结果一致，所有输入保持不变 |

本次内核样本只覆盖 trusted 属性。user 命名空间、特殊标记和大端句柄有构造测试。目录改名的后续验证见 OV02。多底盘生产容器、非 ext4 目录和历史合并仍需独立验证。

## OV01c　直接从 OCI 分层 tar 读取正文

`eaefcb2` 对应 `overlay/2`。已使用旧版 overlay 的作业需重新计划。使用 OCI 模式时，只把普通、未压缩的 tar 作为已授权独立成员。层顺序与本页其他示例一致，从最高层到基础层。若手里是 OCI 镜像配置给出的基础层优先列表，先整体反转，校验值与层一起移动。

`layers.json`

```json
{
  "format":"dre-overlay/1",
  "mode":"oci",
  "layers":[
    {"id":"new","member":"change","root":"."},
    {"id":"old","member":"initial","root":"."}
  ]
}
```

`storage.json`

```json
{
  "members":[
    {"id":"order","path":"layers.json"},
    {"id":"first","role":"oci-tar","path":"base.tar"},
    {"id":"last","role":"oci-tar","path":"new.tar"}
  ],
  "views":[],
  "target":"order",
  "attachments":[
    {"id":"change","role":"oci-tar","view":"last"},
    {"id":"initial","role":"oci-tar","view":"first"}
  ]
}
```

采用上节的计划命令，按需调整 `--directory`。每个 `layers` 项可以另加 `diff_id`。只接受 `sha256:` 后接 64 位小写十六进制，内容为**未压缩 tar 的完整摘要**。与镜像仓库的压缩包摘要需要区分。依据见 [OCI DiffID](https://github.com/opencontainers/image-spec/blob/main/config.md#layer-diffid) 和[层变更集](https://github.com/opencontainers/image-spec/blob/main/layer.md)。

- 给定 DiffID 时逐字节核验。摘要不符或完整性无法核实，该层按缺失处理。没有摘要时仅核对头、边界和命名关系，普通正文缺区按文件位置报告。这种模式不能证明正文未被修改。
- [归档读取器](../internal/fs/ocitar/inventory.go)使用 [Go 标准库 tar](https://pkg.go.dev/archive/tar) 核对头和局部扩展。每项头部缓冲至多 1 MiB。文件内容保持为原成员区间。相同层的合法硬链接归到一个对象。缺省父目录只作为目录合并节点。
- 不加载宿主文件，不执行解包和链接跳转。拒绝跨层硬链接、循环、路径逃逸、重复规范名、稀疏归档、全局 PAX、截短和拼接的归档。未知或冲突的层禁止下层冒充可见结果。
- 本节只处理手头已有的独立层文件。未接入镜像注册表、压缩包索引、运行中容器和 Docker 保存包的自动发现。

### 远端复现

`DRE_REMOTE_LAB=1 python3 test/oci.py ./dre`。由 [Python 独立造样](../test/oci.py)，Go 在原字节位置读取。`go test -parallel=2 -fuzz '^FuzzArchive$' -fuzztime=15s ./internal/fs/ocitar` 用于有时间限制的健壮性抽查。

- 2026-12-21 核对 USTAR、PAX 和 GNU 长文件名，正反条目顺序，目录同层替换、白化、硬链接与符号链接遮蔽。8 条可见路径交付 7 个对象。独立单层和目录限定各自核对。
- 无摘要时，11923 字节正文在偏移 3100 缺失 13 字节，交付 `[0,3100)` 和 `[3113,11923)`。归档头损坏、DiffID 不匹配、指定摘要且正文缺区、缺上层均未暴露下层。9 组异常路径、循环与标记反例通过。
- 通过全包单测、竞态、静态检查、五目标构建、原生 OverlayFS 回归和短时模糊测试。最后一项仅代表本轮输入未触发失败。

## OV02 · 目录改名与跨目录移动

[Linux OverlayFS](https://docs.kernel.org/filesystems/overlayfs.html) 允许只将目录复制到上层，在其扩展属性中保留下层的旧位置。仅按新名称查找下层会漏文件。`overlay/3` 在已有 `dre-overlay/1` 清单中增加可选的 `redirect_dir`。仅在确认原挂载允许目录重定向，且已授权一个受信上层和一个下层时启用。省略或设为 `false` 时沿用原规则。新旧计划和索引需要分开创建。

```json
{
  "format": "dre-overlay/1",
  "mode": "trusted",
  "redirect_dir": true,
  "layers": [
    {"id": "rw", "member": "disk", "root": "upper"},
    {"id": "base", "member": "disk", "root": "base"}
  ]
}
```

### 第三方驱动如何接入

[BindDirectoryMoves](../pkg/namespace/redirect.go) 需要合并视图的版本标识、上层 ID、已解码的上层 `[]namespace.Node`、一个下层 `namespace.Layer` 和按层及对象键索引的文件表。下层先调 `namespace.Overlay`。上层保留原始扩展属性，交给该方法验证。返回合并对象、未能绑定的诊断与错误。将诊断写入扫描批次。普通模式仍用 `Bind`。参见[可独立运行的例子](../examples/overlay/redirect_test.go)。

1. 相对重定向只接受一个旧的文件名，以新目录的父目录为基准。以 `/` 开头的重定向以本次授权的下层根为基准。只查输入表，不访问主机文件、符号链接或设备。拒绝路径穿越、嵌套、链、循环、重复来源和跨命名空间属性。
2. 旧位置必须有上层的白化项（whiteout）。通过 `trusted.overlay.origin` 的卷 UUID、inode 和代次核实下层目录，核实前不给新路径绑定正文。只接受本驱动能解析的 `FILEID_INO32_GEN`。格式与身份缺失、代次不符、目标路径已有不相关下层条目或被不透明目录遮蔽时，保留诊断，不借用同名文件。
3. 按旧目录中各项的相对路径建立新目录视图，原名只留遮挡证据。再次应用上层的新增、删除、修改、仅复制属性和硬链接规则。导出筛选使用合并后可见的路径。两个名字对应同一对象时不重复交付。
4. 当前限定可信的两个目录清单，最多 96 个互不重叠的改名，属性值最多 256 字节。原始与新增名字合计最多 100000 项，遍历有额外工作上限。清单结构不可信时，整个上层按不可用处理。文件自身重定向、数据专用层、多个下层的重定向、目录交换和带 verity 的 metacopy 留待独立验证。OCI 不读取 Linux 目录重定向。

### 验收结果

[内核造样](../test/create-overlay-image.sh)在私有挂载空间创建 64 MiB 的临时 ext4 镜像，以内核合并视图的名字和逐文件摘要为判据。卸载后交给非特权 DRE 进程。[对照程序](../test/overlay.py)包含以下检查。

| 场景 | 实际结果 |
| --- | --- |
| `same/first` 改名为 `same/renamed`，`src/files` 移至 `dst/received` | 17 条可见路径、15 件、50884 字节。保留下层硬链接，属性在上层且正文在下层的 18001 字节文件完整。旧目录筛选无交付 |
| 分别修改两份上层来源句柄的代次，读回属性，`e2fsck -fn` 均通过 | 其余 15 条路径分别对应 14、13 件。原目录之外的可见硬链接仍可用 |
| 只改下层目录 inode 的代次，目录块校验已损坏 | 独立检查器确认校验失效。下层目录不可用，5 个内容独立的上层文件仍可交付 |
| 五处进程退出，旧目录筛选和索引复用 | 续跑与首次执行的候选、覆盖和交付一致。保持清单长度与修改时间不变，仅切换重定向规则，旧索引拒绝交付 |
| [公共方法异常输入](../pkg/namespace/redirect_test.go) | 两种字节序、10000 组不同目录名与输入顺序、50 万次路径模糊测试。拒绝越界与循环，单独核对目标同名、错误身份和缺失下层 |

指定远端执行 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 scripts/verify-filesystems.sh`。此前普通 OverlayFS 的 9 条路径及 OCI 的 USTAR、GNU、PAX 样本同时保留。实际跨盘生产容器与存在多个低层来源的改名尚无结论。

## OV03　三层 userxattr 的数据来源

OV03 将版本升至 `overlay/4`，清单仍为 `dre-overlay/1`。该次变更没有调整独立 ext4 驱动的版本。

## ET09　ext4 目录层的可见文件

当前版本 `overlay/5` 与 `ext4/16` 共用[系统区和映射检查](verification/ET09-system.md)。对 ext4 目录层先核查卷结构、系统文件和目录块，完成层内目录遍历后再解析普通文件。清单、存储成员和层顺序不变，保留原有遮挡和硬链接规则。在五份独立造样的 ext4 卷上，两个目录各有一个同名文件。合并视图只交付上层内容，全卷扫描可分别取回两件。

升级后重建涉及 OverlayFS 的计划和索引，包含使用同一驱动的 OCI 模式。保留旧作业与回执用于查验。清单格式仍为 `dre-overlay/1`。

[Linux OverlayFS 文档](https://docs.kernel.org/filesystems/overlayfs.html)说明了用户扩展属性与数据专用层的区别。[Linux 7.0 挂载参数](https://github.com/torvalds/linux/blob/v7.0/fs/overlayfs/params.c)在常规 userxattr 挂载中禁用 metacopy。DRE 当前没有数据专用层。对常规 `mode=user` 下遇到的空值 `user.overlay.metacopy`，不可依据这个属性将下层同名文件当成正文。仍按原边界拒绝未识别的描述符和未知重定向。

**怎么接入其他分层格式。** 已确认某个名字由文件占用，但无法确定正文来自哪里时，可以返回 [`namespace.UnresolvedFile`](../pkg/namespace/layers.go)。上层同名对象的可见性为未知，保留原因，正文引用为空。下层同名对象仍然被遮住。更高层的仅元数据记录也不能跳过它向下借用正文。其他文件独立判定。若连目录清单都不完整，仍应将整层记为缺失。见[独立示例](../examples/overlay/overlay_test.go)。

**验收方法。** 在指定 Linux 服务器的私有挂载命名空间中，用[临时镜像](../test/create-overlay-image.sh)组装 ext4 上的一个可写上层及两个下层。测试启用 userxattr，由具备挂载权限的隔离进程造样。没有验证普通用户自行挂载。记录内核实际读取的每个文件摘要，卸载后用普通用户执行 [DRE 离线读取](../test/overlay.py)。

| 场景 | 预期和实测 |
| --- | --- |
| 目录合并与覆盖 | 上层 chmod 后完整复制文件。中间层 `opaque=x` 目录下有键值白化项及普通空文件，`opaque=y` 目录下挡住底层旧项。上层另有两个设备号 0:0 的删除标记 |
| 正常三层 | 内核 15 个路径，DRE 交付 14 个文件、32868 字节，包含硬链接别名。12 个被遮挡的对象保留证据 |
| 同名同长反例 | 上下层各 5 字节且内容不同。上层存在空值用户 metacopy 属性。内核读上层返回 EPERM。旧 `overlay/3` 导出下层内容。新版本记录未决和遮蔽两项，其他文件数量和摘要不变 |
| 允许部分恢复、重开索引 | 批次写入后实际退出，再恢复。两个候选分别从索引点选都无输出。按目录选取其余可见文件成功 |
| 版本和配置不匹配 | 新版拒绝继续旧计划和导入旧索引。两个样本误设 trusted 均无输出。源镜像摘要前后一致 |

在指定远端使用 `DRE_PRIVATE_MOUNT=1` 运行 [文件系统验收脚本](../scripts/verify-filesystems.sh)。要复测上一个版本，另设 `DRE_BEFORE_USERXATTR` 为 [#128](https://github.com/zorrozou/dre/pull/128) 构建的命令绝对路径。该比较只读取新建的测试字符串和样本。

### OV03a　防止将枚举失败误判为空目录

带有故意构造的非法 `user.overlay.metacopy` 标记时，在同一台实验机上多次创建新镜像，曾遇到读取根目录返回 `EPERM`，原测试的递归遍历忽略了错误。在最初 24 份样本中复现 1 次，对该样本连续三次枚举失败，逐个直接查找的 6 个文件仍可读取。

[造样脚本](../test/create-overlay-image.sh)现在显式检查每层的目录读取。仅在这个特定反例里，三个已知实验目录的根名称并集用于向内核合并视图逐个查询。该样本中未直接删除又不替换根名。所有可见性、子目录、文件类型、内容摘要仍取自内核的合并挂载点。`probe` 必须返回 `EPERM`。根目录可列出时，对照两套读法的完整清单。其余情形及子目录的非预期错误一律中止，不能回退到下层内容。这个逻辑只用于测试样本，没有改变恢复引擎的判断。

可在前述命令增加 `DRE_OVERLAY_USER_REPEATS=48`，独立重造并核对 48 个新镜像。两种路径的出现次数随样本变化，不设固定占比。必须每次得到相同的 15 个路径及摘要。
