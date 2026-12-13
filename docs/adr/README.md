# 架构决策记录 (Architecture Decision Records)

本目录由项目级 Antigravity 钩子（`.agents/hooks.json` + `.agents/hooks/grill_me_adr.py`）与技能（`grill-me-adr`）自动维护，归档通过 `/grill-me` 架构访谈收敛的关键工程与产品决策。

> 手动全量回填或校验可执行：`make adr-sync` 或 `python3 .agents/hooks/grill_me_adr.py --backfill`。

| 编号 | 决策主题 | 状态 | 日期 | 文档 |
| :--- | :--- | :--- | :--- | :--- |
| ADR-0001 | 扩展ai 对话，不光生成 openui 还可以对话，诊断整个平台的问题，比如号池熔断原因，账号封禁原因，修复方案等等，是否应该使用 wo… | Accepted | 2026-11-13 | [ADR-0001-20261113-扩展ai-对话-不光生成-openui-还可以对话-诊断整个平台的问题.md](./ADR-0001-20261113-扩展ai-对话-不光生成-openui-还可以对话-诊断整个平台的问题.md) |
| ADR-0002 | 对当前的 整体ui 骨架不是很满意 | Accepted | 2026-11-13 | [ADR-0002-20261113-对当前的-整体ui-骨架不是很满意.md](./ADR-0002-20261113-对当前的-整体ui-骨架不是很满意.md) |
| ADR-0003 | 根据现有仓库代码的 api 和功能实现，我们还可以增加哪些功能 | Accepted | 2026-11-13 | [ADR-0003-20261113-根据现有仓库代码的-api-和功能实现-我们还可以增加哪些功能.md](./ADR-0003-20261113-根据现有仓库代码的-api-和功能实现-我们还可以增加哪些功能.md) |
| ADR-0004 | 增加一些状态回现，比如我重登一个账号，只看到重登按钮灰掉了，完全不知道当前是状态和情况，刷新一下页面连按钮都恢复了，这个体验非常不好 | Accepted | 2026-11-14 | [ADR-0004-20261114-增加一些状态回现-比如我重登一个账号-只看到重登按钮灰掉了-完全不知道当.md](./ADR-0004-20261114-增加一些状态回现-比如我重登一个账号-只看到重登按钮灰掉了-完全不知道当.md) |
| ADR-0005 | 图像工坊是否可以增加一些网络上比较热门和评价效果好的生图提示词 | Accepted | 2026-11-14 | [ADR-0005-20261114-图像工坊是否可以增加一些网络上比较热门和评价效果好的生图提示词.md](./ADR-0005-20261114-图像工坊是否可以增加一些网络上比较热门和评价效果好的生图提示词.md) |
| ADR-0006 | 记录一些点子： 免费tts, 免费的视频生成（muse）， 常用工作流（短剧） | Accepted | 2026-11-14 | [ADR-0006-20261114-记录一些点子-免费tts-免费的视频生成-muse-常用工作流-短剧.md](./ADR-0006-20261114-记录一些点子-免费tts-免费的视频生成-muse-常用工作流-短剧.md) |
| ADR-0007 | 当前项目使用了很多临时数据库，应该更改为持久化数据库，比如 图片工坊里我的作品，换浏览器后就没有了 | Accepted | 2026-11-14 | [ADR-0007-20261114-当前项目使用了很多临时数据库-应该更改为持久化数据库-比如-图片工坊里我.md](./ADR-0007-20261114-当前项目使用了很多临时数据库-应该更改为持久化数据库-比如-图片工坊里我.md) |
| ADR-0008 | chat 现在比较简单 | Accepted | 2026-11-14 | [ADR-0008-20261114-chat-现在比较简单.md](./ADR-0008-20261114-chat-现在比较简单.md) |
| ADR-0009 | 详细整理和设计这些免费额度api 需求 | Accepted | 2026-11-14 | [ADR-0009-20261114-详细整理和设计这些免费额度api-需求.md](./ADR-0009-20261114-详细整理和设计这些免费额度api-需求.md) |
| ADR-0010 | Meta Muse Web 逆向工程、多模态视频生成与抗串号架构 | Accepted | 2026-11-15 | [ADR-0010-20261115-meta-muse-web-reverse-proxy-and-anti-collision-architecture.md](./ADR-0010-20261115-meta-muse-web-reverse-proxy-and-anti-collision-architecture.md) |
| ADR-0011 | 发现一个问题，工坊页面布局不统一，有的是全屏，有的是 中间卡片，哪种比较好 | Accepted | 2026-11-16 | [ADR-0011-20261116-发现一个问题-工坊页面布局不统一-有的是全屏-有的是-中间卡片-哪种比较.md](./ADR-0011-20261116-发现一个问题-工坊页面布局不统一-有的是全屏-有的是-中间卡片-哪种比较.md) |
| ADR-0012 | 当前短剧工坊有些问题 | Accepted | 2026-11-16 | [ADR-0012-20261116-当前短剧工坊有些问题.md](./ADR-0012-20261116-当前短剧工坊有些问题.md) |
| ADR-0013 | 我现在需要重构chat 模块 | Accepted | 2026-11-16 | [ADR-0013-20261116-我现在需要重构chat-模块.md](./ADR-0013-20261116-我现在需要重构chat-模块.md) |
| ADR-0014 | 本项目最终目的是agent 驱动，不管是外部还是内部的agent,那么是否所有的api都需要mcp工程化 | Accepted | 2026-11-16 | [ADR-0014-20261116-本项目最终目的是agent-驱动-不管是外部还是内部的agent-那么是.md](./ADR-0014-20261116-本项目最终目的是agent-驱动-不管是外部还是内部的agent-那么是.md) |
| ADR-0015 | GPT Free 与 Grok Free 自动注册机与持久化号池架构方案 | Accepted | 2026-11-18 | [ADR-0015-20261118-gpt-free-与-grok-free-自动注册机与持久化号池架构方案.md](./ADR-0015-20261118-gpt-free-与-grok-free-自动注册机与持久化号池架构方案.md) |
| ADR-0016 | 现在由于出现开发偏差，现在免费的集成云数据库，首选pg 有哪些稳定可靠的可以选 | Accepted | 2026-11-19 | [ADR-0016-20261119-现在由于出现开发偏差-现在免费的集成云数据库-首选pg-有哪些稳定可靠的.md](./ADR-0016-20261119-现在由于出现开发偏差-现在免费的集成云数据库-首选pg-有哪些稳定可靠的.md) |
| ADR-0017 | 基于 DeepSeek Harness (dsh) 插件体系模块化重构内置 Agent 架构 | Proposed | 2026-11-19 | [ADR-0017-20261119-基于-deepseek-harness-dsh-插件体系模块化重构内置-agent-架构.md](./ADR-0017-20261119-基于-deepseek-harness-dsh-插件体系模块化重构内置-agent-架构.md) |
| ADR-0018 | CI/CD 自动发布、多环境 Profile 代理池与 Clash/Mihomo 多端口网关架构 | Accepted | 2026-11-21 | [ADR-0018-20261121-cicd-自动发布-多环境-profile-代理池与-clash-mihomo-多端口网关架构.md](./ADR-0018-20261121-cicd-自动发布-多环境-profile-代理池与-clash-mihomo-多端口网关架构.md) |
| ADR-0019 | 系统配置中心模块与极简引导 `.env` 架构 | Accepted | 2026-11-22 | [ADR-0019-20261122-系统配置中心模块与极简引导-env-架构.md](./ADR-0019-20261122-系统配置中心模块与极简引导-env-架构.md) |
| ADR-0020 | Git Worktree 运行态数据自动回退共享、内核级单实例锁与前端依赖秒级复用架构 | Accepted | 2026-12-05 | [ADR-0020-20261205-git-worktree-shared-runtime-data-and-sandbox.md](./ADR-0020-20261205-git-worktree-shared-runtime-data-and-sandbox.md) |
| ADR-0021 | 视频工坊单条 Muse 短片锚定微调与版本链架构 | Accepted | 2026-12-06 | [ADR-0021-20261206-muse-video-anchor-refine-and-version-chain.md](./ADR-0021-20261206-muse-video-anchor-refine-and-version-chain.md) |
| ADR-0022 | 统一资产库 v2：智能收纳器、复合资产画廊、分层 URL 提取与多模态视觉推理反推 | Accepted | 2026-12-06 | [ADR-0022-20261206-user-asset-vault-v2-smart-intake-and-multimodal-reverse-prompt.md](./ADR-0022-20261206-user-asset-vault-v2-smart-intake-and-multimodal-reverse-prompt.md) |
| ADR-0023 | 视频/短剧工坊 Skill 融合与 P0+P1 架构升级 | Accepted | 2026-12-07 | [ADR-0023-20261207-video-drama-studio-skill-fusion-and-p0p1-upgrade.md](./ADR-0023-20261207-video-drama-studio-skill-fusion-and-p0p1-upgrade.md) |
| ADR-0024 | 统一 MCP 创作入口收敛、图生图防回显修复与短剧工坊 100% 内生闭环 | Accepted | 2026-12-07 | [ADR-0024-20261207-unified-mcp-and-native-short-drama-studio.md](./ADR-0024-20261207-unified-mcp-and-native-short-drama-studio.md) |
| ADR-0025 | 短剧工坊升级为无限画布架构（支持逐集连续创作） | Proposed | 2026-12-08 | [ADR-0025-20261208-short-drama-infinite-canvas-episode-continuity.md](./ADR-0025-20261208-short-drama-infinite-canvas-episode-continuity.md) |
| ADR-0026 | 引入 `cut` 抽象组件层以接入外部剪辑 MCP（如 `agent-cut`） | Proposed | 2026-12-08 | [ADR-0026-20261208-cut-abstraction-component-for-editing-mcp.md](./ADR-0026-20261208-cut-abstraction-component-for-editing-mcp.md) |
| ADR-0027 | 图片/视频工坊舞台布局与作品血缘归类架构 | Proposed | 2026-12-08 | [ADR-0027-20261208-studio-stage-layout-and-work-lineage.md](./ADR-0027-20261208-studio-stage-layout-and-work-lineage.md) |
| ADR-0028 | Meta Muse 双场景旁聊隔离、标准化 Workspace、跨账号懒同步与主聊自动 Rollover 架构 | Accepted | 2026-12-12 | [ADR-0028-20261212-muse-sidechat-workspace-and-rollover-architecture.md](./ADR-0028-20261212-muse-sidechat-workspace-and-rollover-architecture.md) |
| ADR-0029 | 人工在环的 Grok 引导式注册（取代 ADR-0015 自动注册路线） | Proposed | 2026-12-13 | [ADR-0029-20261213-人工在环的-grok-引导式注册-取代-adr-0015-自动注册路线.md](./ADR-0029-20261213-人工在环的-grok-引导式注册-取代-adr-0015-自动注册路线.md) |
