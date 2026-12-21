# 从来源到可恢复文件

一张虚拟盘中可以有阵列成员、分区、逻辑卷、文件系统和一个归档。每层都有自己的寻址范围、版本与证据。将其中一层当成另一层，最容易把缺失误当成零，或者将某个快照的块放进另一个时点。

## 新增支持时选哪一个入口

```mermaid
flowchart TD
    A[授权的离线证据] --> B{能读到什么}
    B -->|盘面和成员| C[只读卷图与区间来源]
    B -->|分布式对象和块| D[已冻结的清单和精确版本]
    B -->|目录层| E[提供每层的对象及可见性证据]
    B -->|有边界的记录| F[记录、文件标记和归档顺序]
    C --> G[分区和文件系统专用驱动]
    C --> H[按字节扫描的雕刻器]
    D --> I[由专用模块恢复对象顺序与路径]
    F --> I
    G --> E
    E --> J[合并命名空间和独立正文引用]
    G --> K[文件对象、版本、流与区间]
    I --> K
    J --> K
    H --> L[证据、缺口、归属和交付判定]
    K --> L
    L --> M[清单、查询与经授权的导出]
```

图中有已实现的调用和未来适配入口。当前命令行只接受已支持的离线来源。应用场景分为以下几种。

- **普通单卷**。输入已经是正确字节视图，写 [Driver](DRIVER_GUIDE.md)，提供 `Spec / Probe / Open / Next`、注册、样本和反例。共享扫描、授权、断点、交付与报告都留在引擎。
- **卷内多设备或快照**。Btrfs 自己解释块组、副本、校验和子卷。APFS 和 OpenZFS 需要各自解析容器或存储池。可以复用[固定时点对象映射](OBJECTS.md)和[分层副本](POINTERS.md)，不能假设它们是 MD。
- **存储变换**。如果功能是把多个来源变成一个逻辑地址空间，例如 [QCOW2](QCOW2.md) 后备层或 [UBI](UBI.md) 擦除块，应接[存储图](STORAGE.md)，让分区、文件系统和雕刻路径共享。盘内路径一律不能自动扩展授权。
- **目录层**。[OverlayFS](OVERLAY.md) 先验证下层元数据和名称，再按遮蔽规则关联正文。没有层顺序和删除语义时保留各自视图，不能推断删除前的可见性。
- **导出和记录**。[离线对象](INVENTORY.md)按精确版本查询。磁带、归档和虚拟目录还需各自提供记录或对象边界、序号和代次。对象键或重复归档名不能直接充当恢复路径。

## 卷、容器与采集方式

这 25 项用于判断接入位置，和[文件系统输入](FILESYSTEMS.md)有交叉，不能相加当作支持数量。每一行的方法是可复用候选，详见[方法和样本](FS_METHODS.md)。右栏只标记有针对性实验的范围。已通过其他软件转换为 RAW 的输入，不能计入本引擎对原格式的支持。

| 来源 | 参考 | 可复用方法 | 专有边界或反例 | 现有证据 |
| --- | --- | --- | --- | --- |
| RAW 与顺序分片 | [已知区间](STORAGE.md) | `OpenGraph` | 授权范围、顺序、绝对偏移和缺段，缺件保持缺口 | [局部实测](../test/storage.py) |
| MBR / EBR / GPT | [分区检查](verification/M2-partition.md) | `OpenGraph` `WalkGuard` | 逻辑扇区和主备关系，冲突分开报告 | [局部实测](../test/partitions.py) |
| Linux MD | [阵列约束](MD.md) | `OpenGraph` `MultiDevice` | 按超级块、事件和角色解释条带与校验，不从文件顺序猜槽位 | [局部实测](../test/mdread.py) |
| LVM2 普通卷 | [PV 与卷组](LVM.md) | `OpenGraph` `MapSections` | 限定已验证的线性、分段和条带关系，检查同一元数据版本 | [局部实测](../test/lvmread.py) |
| LVM2 传统快照 | [写前副本](LVM.md) | `OpenGraph` `Select` | 区分 origin、异常表与快照时点，不借用其他快照的同号块 | [局部实测](../test/lvmsnapshot.py) |
| LVM2 精简卷及快照 | [映射与父卷](LVM.md) | `OpenGraph` `Tree` | 设备 ID 和映射绑定到选定时点，当前零不能证明历史正文 | [局部实测](../test/lvmthin.py) |
| QCOW2 | [镜像与后备层](QCOW2.md) | `OpenGraph` `NewLineage` `Inherit` | 显式批准后备层，拒绝跟随盘内主机路径。分辨未覆盖和显式零 | [局部实测](../test/qcow2.py) |
| NAND 采集 | [主区与带外区](NAND.md) | `NewPages` | 需几何、坏块与纠错状态。缺带外区时不伪造标签 | [局部实测](../test/nand.py) |
| UBI | [逻辑擦除块](UBI.md) | `NewBlocks` `Choose` | 按卷、序号和校验选择物理位置。得到卷不代表恢复 UBIFS 文件 | [局部实测](../test/ubi.py) |
| OCI 未压缩 tar 层 | [目录层](OVERLAY.md) | `Bind` `Path` | 只处理明确授权的层与已支持条目。不能推断整套磁带和通用压缩包能力 | [局部实测](../test/oci.py) |
| VHD | [微软 VHD 说明](https://learn.microsoft.com/en-us/windows/win32/vstor/about-vhd) | `OpenGraph` `Bitmap` `NewLineage` | 区分固定、动态和差分盘，校验父层身份、扇区位图、尾部及起点 | 待接入 |
| VHDX | [VHDX 规范](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-vhdx/83e061f8-f6e2-4de1-91bd-5d518a43d477) | `Select` `NewRing` `Bitmap` `NewLineage` | 验证双头、区域、日志、BAT 和父盘。未定义字节不能认作已知零 | 待接入 |
| VMDK | [QEMU 镜像说明](https://www.qemu.org/docs/master/system/images.html) | `OpenGraph` `MapSections` `NewLineage` | 需已授权的描述符、各段和父子关系。按变体解释 grain 表和流式输入 | 待接入 |
| VDI | [VirtualBox 虚拟存储](https://docs.oracle.com/en/virtualization/virtualbox/7.1/user/storage.html) | `OpenGraph` `NewLineage` `Table` | 检查块映射、快照关系和 UUID，不自动找宿主文件 | 待接入 |
| DMG / UDIF | [镜像驱动说明](https://www.qemu.org/docs/master/system/qemu-block-drivers.html) | `MapSections` `Unit` `PageReader` | 核对段、压缩与空洞的语义。受保护内容只接已授权可读来源 | 待接入 |
| E01 / EWF | [libewf](https://github.com/libyal/libewf) | `MapSections` `Unit` `MemberDigest` | 按采集分段、块表、校验与读错记录构建只读视图。错段不能平移后续位置 | 待接入 |
| AFF4 | [格式标准](https://github.com/aff4/Standard) | `Manifest` `MapSections` `PageReader` | 解析流、映射和证据关联，保留未采集范围，禁止外部地址自动取数 | 待接入 |
| Windows WIM | [WIM 说明](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/capture-and-apply-windows-using-a-single-wim) | `Manifest` `Key` `PageReader` | 按映像、目录条目与共享资源导出，不能当成含未分配磁盘空间的整盘 | 待接入 |
| Android sparse | [采集格式](https://android.googlesource.com/platform/system/core/+/refs/heads/main/libsparse/sparse_format.h) | `MapSections` `ExtractBits` | 区分 RAW、FILL、DONT_CARE 与 CRC，未采集内容不假设为原盘零 | 待接入 |
| Android 动态分区与 Virtual A/B | [动态分区](https://source.android.com/docs/core/ota/dynamic_partitions)及[虚拟更新](https://source.android.com/docs/core/ota/virtual_ab) | `Select` `MapSections` `NewLineage` | 核对 super 元数据、槽位、增量与合并状态。不能混用两个更新时点 | 待接入 |
| Windows LDM | [动态盘](https://docs.kernel.org/admin-guide/ldm.html) | `MultiDevice` `OpenGraph` `MapSections` | 先核对数据库副本和卷、组件、各段关系。不能拿 MD 超级块替代 | 待接入 |
| Storage Spaces | [微软存储空间](https://learn.microsoft.com/en-us/windows-server/storage/storage-spaces/overview) | `MultiDevice` `ReadPointer` `Select` | 需池、虚拟盘和区段映射、版本与真实冗余规则。未获布局不能推断数据列 | 待接入 |
| tar / USTAR / PAX | [归档格式](https://manpages.debian.org/unstable/libarchive-dev/tar.5.en.html) | `Path` `Key` `MapSections` | 需专门处理磁带记录、扩展头、稀疏映射、重复成员和会话边界。现有 OCI 子集单列 | 待接入 |
| CPIO / initramfs | [内核格式](https://docs.kernel.org/driver-api/early-userspace/buffer-format.html) | `WalkGuard` `Path` `Key` `Unit` | 头部、对齐、同 inode、尾标和连续压缩成员分别验证，不将设备节点落到宿主 | 待接入 |
| 加密和完整性层 | [dm-crypt](https://docs.kernel.org/admin-guide/device-mapper/dm-crypt.html)与[dm-verity](https://www.kernel.org/doc/html/latest/admin-guide/device-mapper/verity.html) | `OpenGraph` `MemberDigest` `ReadReplicas` | 只接受已有的合法可读视图和验证依据。密文缺口、完整性错误继续保留，不自动搜寻访问凭据 | 待接入 |

## 先验证什么

1. **同一输出核对来源**。同一文件放在直接卷、条带、快照和不同来源偏移上，交付摘要应相同，物理贡献要能分别追溯。
2. **输入变化**。替换一份成员、父盘或对象版本，让副本缺一个字节，再故意改变标签。旧索引与旧断点不能用于新输入，也不能拼接不同代次的字节。
3. **授权变化**。先恢复整卷，再限定目录、对象或原件摘要。即使内容相同，也须分别验证路径、对象和版本的交付资格。
4. **复现与基线**。保留生成器、外部工具版本、判定标准与失败例。上表只核对入口、可达代码和已有专项用例。与商业软件比较需要对相同输入、相同许可和选项逐件对照。

范围参考 [UFS Explorer Professional Recovery](https://www.ufsexplorer.com/ufs-explorer-professional-recovery/) 和 [R-Studio](https://r-studio.com/) 的公开说明。未运行这两款商业软件，不能据此判定功能或恢复率持平。
