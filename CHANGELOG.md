# Changelog

## [2.6.0](https://github.com/werf/nelm/compare/v2.5.1...v2.6.0) (2026-12-30)


### Features

* add `$Resources` variable to render patches ([#889](https://github.com/werf/nelm/issues/889)) ([c6a6f0e](https://github.com/werf/nelm/commit/c6a6f0e9a53dff0dae202313704af423750a2bd8))
* stop release operations when the release lock is lost ([#896](https://github.com/werf/nelm/issues/896)) ([94a42ad](https://github.com/werf/nelm/commit/94a42ad4ec86a2695de9234193005afde76773df))


### Bug Fixes

* replaced release revision read or overwritten as the selected one ([#888](https://github.com/werf/nelm/issues/888)) ([6d8a718](https://github.com/werf/nelm/commit/6d8a7189af5caa7244170b2e4ae4396d54ba5714))

## [2.5.1](https://github.com/werf/nelm/compare/v2.5.0...v2.5.1) (2026-12-21)


### Bug Fixes

* bound OCI tag listing and update oras-go to v2.7.1 ([#868](https://github.com/werf/nelm/issues/868)) ([4784510](https://github.com/werf/nelm/commit/478451070518dc34da8d0b6f75f8663bed06aa2e))
* dependency condition ignores export-values from values.yaml of the charts ([#856](https://github.com/werf/nelm/issues/856)) ([b1b1476](https://github.com/werf/nelm/commit/b1b14768933254341ee14dfdd467b8624ee0a98f))
* do not claim the process stops after losing a lock lease ([#873](https://github.com/werf/nelm/issues/873)) ([c2b9eb5](https://github.com/werf/nelm/commit/c2b9eb52b2d135bddc4e744f4e7ec379c9992a43))
* keep release locks exclusive and do not hang after losing a lease ([#871](https://github.com/werf/nelm/issues/871)) ([6a75035](https://github.com/werf/nelm/commit/6a750357c83c8f0c5a90e8a38163976d8f7fe5f5))
* secret-values.yaml of a nested subchart doesn't override its values.yaml ([#855](https://github.com/werf/nelm/issues/855)) ([2bd194f](https://github.com/werf/nelm/commit/2bd194f28fcb4222eb69abed85129e3f682ddc6b))
* stop retrying the release of a lost lock lease ([#875](https://github.com/werf/nelm/issues/875)) ([c31e8b4](https://github.com/werf/nelm/commit/c31e8b413f6ce51489173f55ba38fa81e7fc0adb))

## [2.5.0](https://github.com/werf/nelm/compare/v2.4.0...v2.5.0) (2026-12-13)


### Features

* attach signed binaries to GitHub releases ([#852](https://github.com/werf/nelm/issues/852)) ([d6408a2](https://github.com/werf/nelm/commit/d6408a2e5cfa1b58069e457248fa8330a54bc9bc))
* list resources without a significant diff together in plan output ([#771](https://github.com/werf/nelm/issues/771)) ([72ba7bc](https://github.com/werf/nelm/commit/72ba7bcb8d5823b8584637a0511c58ad6a19b169))
* option to also merge extra values into values.yaml of a packed chart ([#854](https://github.com/werf/nelm/issues/854)) ([9d9e28c](https://github.com/werf/nelm/commit/9d9e28ce1f510018cb87f7d8a9b5dec0031fd3bb))
* support releases larger than 1 MiB in Kubernetes storage ([#857](https://github.com/werf/nelm/issues/857)) ([b804383](https://github.com/werf/nelm/commit/b804383417aa24cc93355f71dc1e41757bdcef89))


### Bug Fixes

* don't fail on missing apply managed fields entry in dry-run result ([#837](https://github.com/werf/nelm/issues/837)) ([4ce8d1a](https://github.com/werf/nelm/commit/4ce8d1a0e54aebbda42256886255324868c1d188))
* panic on failed install with hook-failed delete policy and final tracking disabled ([#848](https://github.com/werf/nelm/issues/848)) ([53eee97](https://github.com/werf/nelm/commit/53eee978b00576bf80ba9c50d0cae17c5ecacf6f))
* values schema validation with extra values misses violations and reports wrong ones ([#850](https://github.com/werf/nelm/issues/850)) ([e1d6eed](https://github.com/werf/nelm/commit/e1d6eed3c514f1a9de71c2c3348d0472362c9fe4))

## [2.4.0](https://github.com/werf/nelm/compare/v2.3.0...v2.4.0) (2026-11-27)


### Features

* add `werf.io/delete-on` annotation ([#832](https://github.com/werf/nelm/issues/832)) ([241c2b4](https://github.com/werf/nelm/commit/241c2b409a2e85b7d013e690c118277181f89a02))
* add runnable TypeScript chart scaffold with tests ([#834](https://github.com/werf/nelm/issues/834)) ([c77ca16](https://github.com/werf/nelm/commit/c77ca1698e8ae4791c65df2134a3e1b345c8e6eb))
* **chart:** copy charts with their images between registries and archives ([#810](https://github.com/werf/nelm/issues/810)) ([47a2d34](https://github.com/werf/nelm/commit/47a2d34e7842ed28928c3584da4de155ff9dfd8b))
* **chart:** keep publish-time inputs in .werf-data and deploy them like the original flags ([#809](https://github.com/werf/nelm/issues/809)) ([8b462a9](https://github.com/werf/nelm/commit/8b462a9e2344b77f53511f2a713d071611a3efd4))
* **chart:** pin OCI pulls to one digest, add chart upload and recorded release defaults ([#811](https://github.com/werf/nelm/issues/811)) ([50cd8d8](https://github.com/werf/nelm/commit/50cd8d8bd0057aa59a8fd16f7e99e98a8857d852))
* enable TypeScript charts by default ([#826](https://github.com/werf/nelm/issues/826)) ([d5dafa3](https://github.com/werf/nelm/commit/d5dafa36d8f227c49503f81f687d35cc2b41322b))
* publish Nelm container images ([#825](https://github.com/werf/nelm/issues/825)) ([1b75334](https://github.com/werf/nelm/commit/1b75334450a19f31a0c6ba3732022eb67a6c0091))
* run TypeScript charts with Node.js instead of Deno ([#816](https://github.com/werf/nelm/issues/816)) ([2dfe6d3](https://github.com/werf/nelm/commit/2dfe6d3186b75d1e579442170e59e26dda01cd03))
* warn about secret values that lost their type in the legacy format ([#796](https://github.com/werf/nelm/issues/796)) ([9a28575](https://github.com/werf/nelm/commit/9a28575ad2537e12795dc843a3c85abb9db05be8))


### Bug Fixes

* apply .werf-data of a published dependency that is out of the version range of its alias ([#823](https://github.com/werf/nelm/issues/823)) ([7866027](https://github.com/werf/nelm/commit/78660276c3de138bb3c40db670ae8a24dd3d8921))
* apply export-values from chart values regardless of dependency order ([#804](https://github.com/werf/nelm/issues/804)) ([3c2bfb3](https://github.com/werf/nelm/commit/3c2bfb3085e9147f17c26b202f0569c1c773d846))
* apply export-values from user values to dependency out of version range ([#791](https://github.com/werf/nelm/issues/791)) ([83c4612](https://github.com/werf/nelm/commit/83c4612a6ecad2fae7510e7287115451492ff05f))
* apply secret-values.yaml of v3 and undeclared subcharts ([#795](https://github.com/werf/nelm/issues/795)) ([1817f8b](https://github.com/werf/nelm/commit/1817f8b46aea05054dad4ed7ee09561bb3ae22f3))
* auto-rollback fails after a failed resource apply ([#845](https://github.com/werf/nelm/issues/845)) ([604d596](https://github.com/werf/nelm/commit/604d5969f89188da2cf5f8b95349fa638c6d6564))
* delete resources of the last deployed revision after a pending or failed revision ([#792](https://github.com/werf/nelm/issues/792)) ([98d48db](https://github.com/werf/nelm/commit/98d48dbbadbb4d93a34fc4762a9675b15f8e3665))
* deploy fails when the history limit prunes an earlier deployed revision ([#841](https://github.com/werf/nelm/issues/841)) ([290ebc2](https://github.com/werf/nelm/commit/290ebc293eea9b82a9a49f23816240a3406d23a4))
* do not report a just-updated Deployment ready before its rollout ([#843](https://github.com/werf/nelm/issues/843)) ([2978364](https://github.com/werf/nelm/commit/2978364f599255b80fb0e9a2d629453f87eaecf7))
* export root chart globals from export-values of nested charts ([#794](https://github.com/werf/nelm/issues/794)) ([63f02a0](https://github.com/werf/nelm/commit/63f02a069573b9ebdf860d4dfa723aaff3a79e78))
* **helm:** confirm Unknown resources with a live GET in WaitForDelete ([#793](https://github.com/werf/nelm/issues/793)) ([cfdde29](https://github.com/werf/nelm/commit/cfdde29984fb8e52ccb495818cc023c107049373))
* lookalike keys such as `werf-io/weight` no longer act as `werf.io/*` and `helm.sh/*` annotations ([#799](https://github.com/werf/nelm/issues/799)) ([ae91bc5](https://github.com/werf/nelm/commit/ae91bc5052a5b17ff653e5b0e31fe7535b34ab44))
* mark revisions left pending by an interrupted deploy as failed ([#798](https://github.com/werf/nelm/issues/798)) ([30c6dfb](https://github.com/werf/nelm/commit/30c6dfb41b96014586c0aa8963cb38cd9c55aabf))
* NELM_SET and other env vars for --set* flags are split on commas ([#840](https://github.com/werf/nelm/issues/840)) ([f07ed8b](https://github.com/werf/nelm/commit/f07ed8b1cef27263750a186c0003a0f0e10234fa))
* release is never up to date after rollback ([#842](https://github.com/werf/nelm/issues/842)) ([58c355e](https://github.com/werf/nelm/commit/58c355e1c39701f850751f28c058749cbe4823d3))
* release with numeric --set values never skipped as up to date ([#786](https://github.com/werf/nelm/issues/786)) ([aae38de](https://github.com/werf/nelm/commit/aae38de59683a7fe6c11dbccf681567591b68e61))
* restore WERF_SECRET_KEY after actions instead of leaking it into the process ([#788](https://github.com/werf/nelm/issues/788)) ([77de34a](https://github.com/werf/nelm/commit/77de34a84df6260b65629040d695150ad5b97d6b))
* roll back the release on SIGINT/SIGTERM and on timeout with --auto-rollback ([#846](https://github.com/werf/nelm/issues/846)) ([30f4a51](https://github.com/werf/nelm/commit/30f4a51ae171a67a622bc1f2784f7e76c4df6e96))
* route values and dependency messages of the Helm fork through the Nelm logger ([#805](https://github.com/werf/nelm/issues/805)) ([9f1200c](https://github.com/werf/nelm/commit/9f1200cfc66974b290cae915ed217b18a1e54bf8))
* skip no-op deploy of a chart with an internal state=ready deploy-dependency ([#789](https://github.com/werf/nelm/issues/789)) ([df6a7e0](https://github.com/werf/nelm/commit/df6a7e09dca6d95a85e6117992d79cccd8511d7f))
* timeout error can be printed in the middle of the operations report ([#847](https://github.com/werf/nelm/issues/847)) ([788f630](https://github.com/werf/nelm/commit/788f6302074b58fd75dc38ed2f582fad4c9f5ac8))
* v3 charts import --values and --set* and warn about ignored export-values ([#803](https://github.com/werf/nelm/issues/803)) ([1b35754](https://github.com/werf/nelm/commit/1b357544f53f0fdcd80bebabc162af9609bc2767))
* warn about export-values and import-values paths set in no values ([#806](https://github.com/werf/nelm/issues/806)) ([ca0491f](https://github.com/werf/nelm/commit/ca0491f1cef6db8d6cc67f27e41933f47bf74428))
* warn on chart pack about skipped export-values and import-values ([#821](https://github.com/werf/nelm/issues/821)) ([e2464b4](https://github.com/werf/nelm/commit/e2464b4428241f1b8b1fd54afc7c254f7f4f8547))
* warn when a resource being deployed is already being deleted ([#790](https://github.com/werf/nelm/issues/790)) ([b4c9403](https://github.com/werf/nelm/commit/b4c9403b50fcc7ef6282a6025f85c2264c1290ed))

## [2.3.0](https://github.com/werf/nelm/compare/v2.2.1...v2.3.0) (2026-11-03)


### Features

* `werf.io/triggers-release` annotation ([#779](https://github.com/werf/nelm/issues/779)) ([2d3e5fb](https://github.com/werf/nelm/commit/2d3e5fb3d4b96590faaf70d26c9ef8b766ca7917))
* support debug in jq patches ([#785](https://github.com/werf/nelm/issues/785)) ([7500e9e](https://github.com/werf/nelm/commit/7500e9ed1cc9566eb554f2c0e49c78b68da682a9))


### Bug Fixes

* apply export-values and import-values to --values, --secret-values, --set and service values ([#773](https://github.com/werf/nelm/issues/773)) ([1209451](https://github.com/werf/nelm/commit/12094518068ff5f62ef858098786d3ca034899aa))
* do not warn about export-values parents set only in user or service values ([#775](https://github.com/werf/nelm/issues/775)) ([35cb144](https://github.com/werf/nelm/commit/35cb144b1f07debc745173a83cd6dc61afc5ee71))
* don't wait for absence of PVCs and PVs removed from the chart ([#777](https://github.com/werf/nelm/issues/777)) ([4f5c2a7](https://github.com/werf/nelm/commit/4f5c2a7439339dd396fe73dad9204d6b1dd2f8c0))
* make export-values precedence consistent across all values layers ([#774](https://github.com/werf/nelm/issues/774)) ([f5d9451](https://github.com/werf/nelm/commit/f5d94517403e0232bf62b4154daf924ef01d24c0))
* stop leaking informers and their caches after tracking ([dc619a2](https://github.com/werf/nelm/commit/dc619a265b074676d4d567be62e1757af123e4a0))

## [2.2.1](https://github.com/werf/nelm/compare/v2.2.0...v2.2.1) (2026-10-28)


### Bug Fixes

* allow recreating resources with helm.sh/resource-policy ([#781](https://github.com/werf/nelm/issues/781)) ([431777d](https://github.com/werf/nelm/commit/431777d40f7741db63372aec88d62bc98ca39626))
* give secret values their documented precedence ([#772](https://github.com/werf/nelm/issues/772)) ([dcb769e](https://github.com/werf/nelm/commit/dcb769e6d4d491ae57768ecab4de3508b107e94c))

## [2.2.0](https://github.com/werf/nelm/compare/v2.1.0...v2.2.0) (2026-10-23)


### Features

* add `--log-width` flag to set the log output width ([b0b22eb](https://github.com/werf/nelm/commit/b0b22eb50bca4618a8914042384cf14a521e554f))
* install a ChartRender result without rendering the chart again ([#762](https://github.com/werf/nelm/issues/762)) ([d6302bb](https://github.com/werf/nelm/commit/d6302bb5f24d98a781a89eb62d667695f5fe4f09))


### Bug Fixes

* respect `--no-pod-logs` with `--use-plan` ([3065051](https://github.com/werf/nelm/commit/30650512b08ab443cc09416962660a5fd2651395))
* respect `--release-history-limit` with `--use-plan` ([65c0139](https://github.com/werf/nelm/commit/65c01393de409004650dcd8f4137010a122d8f9c))
* show and apply saved plans that contain a blind apply ([#765](https://github.com/werf/nelm/issues/765)) ([94814d4](https://github.com/werf/nelm/commit/94814d40d33456cd6b8b4c227a487ba01bcb995b)), closes [#746](https://github.com/werf/nelm/issues/746)
* treat incomplete resource dependencies as internal ([#769](https://github.com/werf/nelm/issues/769)) ([6f92f53](https://github.com/werf/nelm/commit/6f92f53257d2f8eaa520fca80f0624a5a682516d))

## [2.1.0](https://github.com/werf/nelm/compare/v2.0.1-alpha.2...v2.1.0) (2026-10-16)


### Features

* expose release labels in the v3 release get result ([#753](https://github.com/werf/nelm/issues/753)) ([f33bf9e](https://github.com/werf/nelm/commit/f33bf9e689a54cdf5de2fb2723bb8542a6344f0d))
* own Helm-compatible release storage with streamed reads ([#745](https://github.com/werf/nelm/issues/745)) ([9fc1003](https://github.com/werf/nelm/commit/9fc1003d96b6a7deee1502847b29eeba6dad21a5))
* read release annotations from storage metadata ([#752](https://github.com/werf/nelm/issues/752)) ([eff9057](https://github.com/werf/nelm/commit/eff9057778efab83417a0eabc5fe2c991ff61f28))
* report legacy progress phases ([#751](https://github.com/werf/nelm/issues/751)) ([54b0fdd](https://github.com/werf/nelm/commit/54b0fdd3dc65caf63d46abfe026a86e3463805d7))


### Bug Fixes

* allow upgrades from legacy delete-dependency annotations ([#755](https://github.com/werf/nelm/issues/755)) ([1abada4](https://github.com/werf/nelm/commit/1abada485c7d8aacb2b4fb998e972b360c0d0f0a))


### Miscellaneous Chores

* switch to stable release versioning ([#750](https://github.com/werf/nelm/issues/750)) ([39a4b70](https://github.com/werf/nelm/commit/39a4b70eb95620a5496d67edd4b5c9057afdd197))

## [2.0.1-alpha.2](https://github.com/werf/nelm/compare/v2.0.0-alpha.2...v2.0.1-alpha.2) (2026-10-09)


### Bug Fixes

* set content cache for the chart downloader ([5416f86](https://github.com/werf/nelm/commit/5416f866760c8e4297902d21e650a55507faa443))

## [2.0.0-alpha.2](https://github.com/werf/nelm/compare/v2.0.0-alpha.1...v2.0.0-alpha.2) (2026-10-07)


### Features

* new major 2.0 release ([#576](https://github.com/werf/nelm/issues/576)) ([87dd3c7](https://github.com/werf/nelm/commit/87dd3c7efe6a9d844dcb77110d8fb42d7cd1d3ca))


### Bug Fixes

* pass root context from --set-root-json to templates ([#743](https://github.com/werf/nelm/issues/743)) ([8a091b3](https://github.com/werf/nelm/commit/8a091b36a85c75e73182549f01d3d842c38a5949))
* preserve release info annotations in release storage ([#742](https://github.com/werf/nelm/issues/742)) ([476d201](https://github.com/werf/nelm/commit/476d20183e9c0cd39392e258ec9eb1d59a217698))
* recreate StatefulSet and other custom-validated kinds on immutable field change ([#733](https://github.com/werf/nelm/issues/733)) ([7d2829e](https://github.com/werf/nelm/commit/7d2829eb13734c717bcf08747c272628f963a0a8))


### Miscellaneous Chores

* release 2.0.0-alpha.2 ([387f786](https://github.com/werf/nelm/commit/387f78685e1ac52166de4eb660daee61ec8a2da1))

## [1.31.1](https://github.com/werf/nelm/compare/v1.31.0...v1.31.1) (2026-10-01)


### Bug Fixes

* recreate StatefulSet and other custom-validated kinds on immutable field change ([#733](https://github.com/werf/nelm/issues/733)) ([7d2829e](https://github.com/werf/nelm/commit/7d2829eb13734c717bcf08747c272628f963a0a8))

## [2.0.0-alpha.1](https://github.com/werf/nelm/compare/v1.22.0...v2.0.0-alpha.1) (2026-09-29)


### ⚠ BREAKING CHANGES

* new major release 2.0

### Features

* ability to init ts files with WerfRenderContext type ([#593](https://github.com/werf/nelm/issues/593)) ([4b90254](https://github.com/werf/nelm/commit/4b90254854087286ab615da8ace1381037ceca31))
* **action:** return rendered resources from ReleaseInstall ([#718](https://github.com/werf/nelm/issues/718)) ([312d2f2](https://github.com/werf/nelm/commit/312d2f269472a50c73d89edae914e0b051c73f3f))
* add --diff-patches and patches.yaml support ([9241ea8](https://github.com/werf/nelm/commit/9241ea8a51d07fbe6c8b6f41c470752eda8e2a15))
* add --lookup-resources flag for offline lookup in render/lint commands ([#657](https://github.com/werf/nelm/issues/657)) ([a984242](https://github.com/werf/nelm/commit/a984242ee37ecc17dfa711450102955ed571a907))
* add `renderPatches` support for --patches/patches.yaml ([#696](https://github.com/werf/nelm/issues/696)) ([191171c](https://github.com/werf/nelm/commit/191171c87ea1804baaaeb97c30b5b23399d9e58c))
* add `werf.io/resource-policy` annotation ([5a2517f](https://github.com/werf/nelm/commit/5a2517f7c0817716f0686de8fa26e97f23c95609))
* add automatic deploy dependency detection for KEDA ScaledObjects ([#631](https://github.com/werf/nelm/issues/631)) ([6ccf7ec](https://github.com/werf/nelm/commit/6ccf7ec6c431394225c1bf6524fd18cf8022f1fd)), closes [#456](https://github.com/werf/nelm/issues/456)
* add case-insensitive-condition-tracking feature gate ([3d2d2d0](https://github.com/werf/nelm/commit/3d2d2d0bdfaa69ec64383ec7829ee351712758a0))
* add case-insensitive-condition-tracking feature gate ([5647588](https://github.com/werf/nelm/commit/56475887b199ac2ca35c30b1c7ae16089cefdc89))
* add DockerConfig flag ([#605](https://github.com/werf/nelm/issues/605)) ([d0b1f53](https://github.com/werf/nelm/commit/d0b1f53ad8413973d67045b330288892c07e2770))
* add feat gate to own deckhouse-controller fields ([6092c11](https://github.com/werf/nelm/commit/6092c11447c48613b98a647a861186febc432a18))
* add LegacyPatches option for programmatic patches ([#720](https://github.com/werf/nelm/issues/720)) ([8103cd3](https://github.com/werf/nelm/commit/8103cd3dbbab31d5303d8a5515bb2ffed721f413))
* add LintMode in chart render options and pass it to the Helm engine ([#695](https://github.com/werf/nelm/issues/695)) ([f5cff5a](https://github.com/werf/nelm/commit/f5cff5ada8b94b2c7cac0c023b861e894517b607))
* add option `LegacyNoReleaseLock` to install/uninstall/rollback actions ([#656](https://github.com/werf/nelm/issues/656)) ([da9a86a](https://github.com/werf/nelm/commit/da9a86ab9e1c2d9af5e33d469c888ba976ed29cf))
* adopt `chart ts init` for werf ([#594](https://github.com/werf/nelm/issues/594)) ([671cf54](https://github.com/werf/nelm/commit/671cf545c12d6e05e4ce5d2dfac91ca01f1ac153))
* allow to disable values schema validation ([#616](https://github.com/werf/nelm/issues/616)) ([ec40944](https://github.com/werf/nelm/commit/ec40944e34248a4c86bdffdfdf93a4f21dded69e))
* always track resource conditions case-insensitively ([0585a1f](https://github.com/werf/nelm/commit/0585a1f4041e9e12b429ba02806ccb4490b8e93c))
* bump default local kube version for rendering to 1.36.0 ([2159f96](https://github.com/werf/nelm/commit/2159f962147e50f6ad8e33b9d24039799a8947d0))
* case insensitive group/version/kind for `deploy/delete-dependency` ([#626](https://github.com/werf/nelm/issues/626)) ([adf8a42](https://github.com/werf/nelm/commit/adf8a42899d5bbd523883ad4a0594fe67d16ccf7))
* clean null fields in rendered manifests by default for better compat ([e9bbd6e](https://github.com/werf/nelm/commit/e9bbd6e25a02ac304d2d14ec82425724161fba02))
* deno runtime for typescript ([#565](https://github.com/werf/nelm/issues/565)) ([942d8aa](https://github.com/werf/nelm/commit/942d8aad2341079757e2130fd5402106201bc9d6))
* embed deno binary into release binaries behind embeddeno tag ([cb96a15](https://github.com/werf/nelm/commit/cb96a15b9c26a41ea452287709e25265b8a0aede))
* embed kubeconform validation schemas into the binary ([#673](https://github.com/werf/nelm/issues/673)) ([f6ce79b](https://github.com/werf/nelm/commit/f6ce79b3fd4cf716cf06d7de16f3073acf603182))
* enhance Deno embedding process and sync platform lists ([615df53](https://github.com/werf/nelm/commit/615df530ca9d2bbcde6b2e15e58cb6bdb4e2cefa))
* explain required install with no planned resource changes ([cdbacfd](https://github.com/werf/nelm/commit/cdbacfdd1f06c3e4abaaeeb6d0e65992a0bb6966))
* explain required install with no planned resource changes ([#645](https://github.com/werf/nelm/issues/645)) ([cdbacfd](https://github.com/werf/nelm/commit/cdbacfdd1f06c3e4abaaeeb6d0e65992a0bb6966))
* expose operation graph in progress report ([#717](https://github.com/werf/nelm/issues/717)) ([7bf3d70](https://github.com/werf/nelm/commit/7bf3d70bca9f8bdae578b3faf92f31fec9137578))
* expose plan artifact in actions api ([#586](https://github.com/werf/nelm/issues/586)) ([1a42481](https://github.com/werf/nelm/commit/1a42481cfbb2251db7b36fc98f47296389c14874))
* expose the render context to render patches as jq variables ([#727](https://github.com/werf/nelm/issues/727)) ([778e12c](https://github.com/werf/nelm/commit/778e12cdae3a71bbe326eb5c39510243f42998ce))
* fail on invalid annotations or labels ([#614](https://github.com/werf/nelm/issues/614)) ([a8c983f](https://github.com/werf/nelm/commit/a8c983f5ba6874303988438204d50b1ceb917fef))
* forbid resource recreation if helm.sh/resource-policy set ([d1b6297](https://github.com/werf/nelm/commit/d1b62972befb7ca750ac84ec4f9f5760e862314f))
* improve runtime annotations and labels handling ([#615](https://github.com/werf/nelm/issues/615)) ([73d4a88](https://github.com/werf/nelm/commit/73d4a88af39e19e57ac4e5762260ae20c6363f1c))
* move repo commands from root to chart repo ([#640](https://github.com/werf/nelm/issues/640)) ([ec0af5b](https://github.com/werf/nelm/commit/ec0af5b0ee1382045f09b68b762e8813a427f37b))
* native Chart v3 and Release v2 support ([ae98e04](https://github.com/werf/nelm/commit/ae98e045c5384ec776ce4991e850e4e1f82cc001))
* new major release 2.0 ([961ca04](https://github.com/werf/nelm/commit/961ca04a485a0f9b2d2ace0bb92c2f8b0f5bd93f))
* new release history ([074d350](https://github.com/werf/nelm/commit/074d3505764f00bc8a4d0f863b88bf988a44da74))
* port --lookup-resources and --no-create-namespace from main ([#671](https://github.com/werf/nelm/issues/671)) ([0d2b4e0](https://github.com/werf/nelm/commit/0d2b4e06f3a6d2cc5196a3ae3a02c4ce0e24ea90))
* read release history as metadata instead of full bodies ([#723](https://github.com/werf/nelm/issues/723)) ([0bbee61](https://github.com/werf/nelm/commit/0bbee61e2eef6322fe406339105d4bc8035d9ed6))
* remove deprecated external dependencies annotations ([#625](https://github.com/werf/nelm/issues/625)) ([8528a0a](https://github.com/werf/nelm/commit/8528a0abf3f90d97560ab59b557499c412a4dfdb))
* set default delete propagation policy to backgound ([#623](https://github.com/werf/nelm/issues/623)) ([4a0b1e8](https://github.com/werf/nelm/commit/4a0b1e832649640fd1546e1675364eff98e1263a))
* speed up chart rendering by parsing each manifest once ([#730](https://github.com/werf/nelm/issues/730)) ([40c15f4](https://github.com/werf/nelm/commit/40c15f4e3a8e7e766f5d690c91a735a847a0fccf))
* support authenticated secret values ([#706](https://github.com/werf/nelm/issues/706)) ([16e45e2](https://github.com/werf/nelm/commit/16e45e2e628b2903e1060ed2086c559ee705d9ff))
* support external dependencies for deploy-dependency and delete-dependency annotations ([#617](https://github.com/werf/nelm/issues/617)) ([581acf9](https://github.com/werf/nelm/commit/581acf90db86251e22fad8e9e8e933ce89f83336))
* switch to goccy/go-yaml and improve parse error context ([#572](https://github.com/werf/nelm/issues/572)) ([826a6f7](https://github.com/werf/nelm/commit/826a6f789be40b5a3f1cd9b877d8a41057e71ce9))
* track managed-services.deckhouse.io resources ([2dc75a3](https://github.com/werf/nelm/commit/2dc75a38f2b05c4cf6c7a66e92e2c018d7756c0f))
* upgrade to helm v4.2.0 ([#627](https://github.com/werf/nelm/issues/627)) ([ea85faf](https://github.com/werf/nelm/commit/ea85faf1e8c8209d9b58879bcc952583b02e9d82))
* use transformers and patchers on rollback ([#624](https://github.com/werf/nelm/issues/624)) ([18ad551](https://github.com/werf/nelm/commit/18ad551d41f5acfd7cee25762b91cdc103764814))


### Bug Fixes

* --set-root-json not working ([08c8522](https://github.com/werf/nelm/commit/08c852246d1253dc9d5557be30a01e6ffc49dbbc))
* --set/set-file/set-string flags incorrectly split on commas ([64ef060](https://github.com/werf/nelm/commit/64ef06036d51cff11a43819a1191bc6329ce7e51))
* `werf.io/deploy-dependency` didn't work if no readiness operation in plan or if `namespace=releasens` ([4c9dd90](https://github.com/werf/nelm/commit/4c9dd90629b9e49563f74773c6df41ae504e23c6))
* `werf.io/resource-policy` should only respect skip-delete from live ([ddfb620](https://github.com/werf/nelm/commit/ddfb620f23e2caae4c27c44bb85ebd4f82f0c4db))
* accidental removal of unknown resource field managers ([#580](https://github.com/werf/nelm/issues/580)) ([16b6e4c](https://github.com/werf/nelm/commit/16b6e4c6051e9bd696b20cbd0ee1917c619a8fbe))
* add SetupColorLevel function for enhanced logging color configuration (for werf) ([#620](https://github.com/werf/nelm/issues/620)) ([438a1e2](https://github.com/werf/nelm/commit/438a1e2b230532fcc45a2ed6bfcff348c009938f))
* adopt managed fields after migration from helm to nelm ([#582](https://github.com/werf/nelm/issues/582)) ([b9a9895](https://github.com/werf/nelm/commit/b9a98951ca4988835e11b0ede77e424810da7409))
* autodetection of ServiceAccount dependencies for ClusterRoleBinding and RoleBinding resources ([#632](https://github.com/werf/nelm/issues/632)) ([e9ea5da](https://github.com/werf/nelm/commit/e9ea5da1e1ef7606979aab5a45ea058b48837476))
* better error message when kube client request timed out ([dc11213](https://github.com/werf/nelm/commit/dc11213b4fa89a749b5f7c5fb1199c611d646484))
* cleanup TODOs for major ([#663](https://github.com/werf/nelm/issues/663)) ([8f85359](https://github.com/werf/nelm/commit/8f85359dc1d45dacb3b4cb0b3e4d7de807d5966e))
* clientFactory=nil breaks werf tests ([7a758a4](https://github.com/werf/nelm/commit/7a758a486e9daef4d1b33342916af0591dfd7b1d))
* close LegacyReportCh on action return ([#629](https://github.com/werf/nelm/issues/629)) ([78033c6](https://github.com/werf/nelm/commit/78033c656d87290b24c540ec292608bf3a21fb66))
* correct fork:helm:sync task ([74d3ea4](https://github.com/werf/nelm/commit/74d3ea4ff724173eddb4ded8f33efc5194e50902))
* create release namespace under strict RBAC, `--no-create-namespace` flag ([#662](https://github.com/werf/nelm/issues/662)) ([3d389ef](https://github.com/werf/nelm/commit/3d389efe5cbc46a514af521f9072075f538acf68))
* deploy ns on pre-pre-install stage ([#630](https://github.com/werf/nelm/issues/630)) ([816d8c1](https://github.com/werf/nelm/commit/816d8c1fbc9610609bfdc61084b3b0848606b20d))
* don't block deploy when Helm managed fields reconstruction hits incompatible historical manifest ([b684451](https://github.com/werf/nelm/commit/b684451bcb4689225c96589fecec53753d886481))
* don't hard-fail on unsupported env vars ([7bc4769](https://github.com/werf/nelm/commit/7bc47694c107205e8519a82f21b65a4e88cc6e33))
* don't hard-fail on unsupported env vars ([3651474](https://github.com/werf/nelm/commit/365147407ec5e9d1624c2132062b45695615d39c))
* exclude external dependencies from readiness forcing ([b4771c6](https://github.com/werf/nelm/commit/b4771c646edee72cbf26757fb027e70d389ea4d6))
* format taskfile ([ee84ed7](https://github.com/werf/nelm/commit/ee84ed77ac0d5cde679fc66a6d27d87c851e3b80))
* goroutine leak in watch error channel consumer for ReleaseInstall, ReleaseUninstall and ReleaseRollback ([#585](https://github.com/werf/nelm/issues/585)) ([9fd804c](https://github.com/werf/nelm/commit/9fd804c04354eadc949dee88838bb5c42ad318b7))
* hangs on very long pod log lines ([#638](https://github.com/werf/nelm/issues/638)) ([6e75224](https://github.com/werf/nelm/commit/6e75224d27d1ad2fef1620bbf10e72868ca9ca2b))
* harden deno embedding per review findings ([62d593f](https://github.com/werf/nelm/commit/62d593ff8fb413e6dcd1e9dc13b749fec90f1375))
* HelmCompatibleTracking mode should allow annotations override ([6c7e6f4](https://github.com/werf/nelm/commit/6c7e6f429c37126160f0bb657904966ef4bef618))
* **helm:** serialize action configuration initialization ([#686](https://github.com/werf/nelm/issues/686)) ([ec98995](https://github.com/werf/nelm/commit/ec98995b35c2efc2460cc6451a3d608833951e5f))
* ignore helm.sh(werf.io)/resource-policy: keep from cluster ([79ce86a](https://github.com/werf/nelm/commit/79ce86ac06dea4f891a4f19d3ad888fa723a53b1))
* increase default webhook retry timeout ([594eb86](https://github.com/werf/nelm/commit/594eb8622a7f7408d18d4618128d014e6110ed93))
* injected service values might break values.schema.json ([1c5d25e](https://github.com/werf/nelm/commit/1c5d25ec2a2768aa7e45b6d08367e58694a6c836))
* make pods/controllers depend on rolebindings ([#634](https://github.com/werf/nelm/issues/634)) ([233e123](https://github.com/werf/nelm/commit/233e1232890bff0682ba9bb2c1638657aff17297))
* match more webhook errors to retry on them ([6f90689](https://github.com/werf/nelm/commit/6f9068971c32c9ed44d882e61405c935f73270a3))
* no more "no match for resource kind" errors ([679e6ec](https://github.com/werf/nelm/commit/679e6ec795cc08823ef783e288c15ac5668b7e3b))
* noop resources sent to legacyprogressreporter too ([cb25490](https://github.com/werf/nelm/commit/cb254907c5499a7c47f5034e7797aeeb64f828b8))
* optimize `release get` ([6707d35](https://github.com/werf/nelm/commit/6707d353c5ab1f3dc0c01c9c3fb074564d76b047))
* optimize memory usage of release list ([#711](https://github.com/werf/nelm/issues/711)) ([2a19028](https://github.com/werf/nelm/commit/2a19028ca850bd431b5f85f524ded52e0888caef))
* optimize plan building for large releases ([#709](https://github.com/werf/nelm/issues/709)) ([aba6e3a](https://github.com/werf/nelm/commit/aba6e3a7874d957ee1b43eb8669cafa44f3f9c3e))
* optimize validation args ([9d04918](https://github.com/werf/nelm/commit/9d049189ce4e8ba2035cf26837dde4c831c34e34))
* panic if channel for legacy progress reporter closed ([#618](https://github.com/werf/nelm/issues/618)) ([0e6945c](https://github.com/werf/nelm/commit/0e6945ce047c67c6e23a52de7ba06372ffcf383b))
* pass NoPodLogs to kubedog ([#621](https://github.com/werf/nelm/issues/621)) ([46e98e9](https://github.com/werf/nelm/commit/46e98e9ce2cf08cdaf879c6606754b8acb47badc))
* pass NoPodLogs to kubedog ([#622](https://github.com/werf/nelm/issues/622)) ([069609f](https://github.com/werf/nelm/commit/069609f63b214323d7ca1ebc9818e200818888ca))
* pass option for yaml validator to allow duplicate map key ([#584](https://github.com/werf/nelm/issues/584)) ([cd34ead](https://github.com/werf/nelm/commit/cd34ead6f9a18ccbc99caf501d4d740a916cf0ef))
* pin deno digests in the repository instead of fetching them ([4c91c3a](https://github.com/werf/nelm/commit/4c91c3a739c5db511f06003cb19495c8a824543e))
* prevent concurrent Helm configuration races ([#688](https://github.com/werf/nelm/issues/688)) ([6f46733](https://github.com/werf/nelm/commit/6f46733610da6a3a2722c7f95d8ea275d0c34123))
* prevent panic when release deletion fails ([#715](https://github.com/werf/nelm/issues/715)) ([4820837](https://github.com/werf/nelm/commit/482083796e57e5ce9faefb18223776bb32ca7e59))
* prevent progress printer race ([#690](https://github.com/werf/nelm/issues/690)) ([0609686](https://github.com/werf/nelm/commit/06096861c10698f1dcb23bba0629be7d6edb8c2b))
* print engine.Render() result on debug level ([#570](https://github.com/werf/nelm/issues/570)) ([9a7591e](https://github.com/werf/nelm/commit/9a7591e58b8329ebdaa3471e926ee68f5dabd265))
* register go-client auth plugins ([#670](https://github.com/werf/nelm/issues/670)) ([fec1159](https://github.com/werf/nelm/commit/fec11597241b54945e32bd9a924b0945ee379c47))
* release had pending status after error instead of failed ([#587](https://github.com/werf/nelm/issues/587)) ([ead2882](https://github.com/werf/nelm/commit/ead28823369d9a011506b52da57c1a672d6aa90c))
* remove support for all legacy HELM_* env vars ([#611](https://github.com/werf/nelm/issues/611)) ([3a2264e](https://github.com/werf/nelm/commit/3a2264e5ca5bdeed6734a9f6cdcbb1c0cceb3a20))
* remove unsupported os/arch from getDownloadLink ([3abafee](https://github.com/werf/nelm/commit/3abafee7837e7fab412f2c47287a4e626b7a35ad))
* repair ai lookup tests after helm fork api changes ([#676](https://github.com/werf/nelm/issues/676)) ([2a29517](https://github.com/werf/nelm/commit/2a29517d8d19ab606c5cd7cb24f55e3d394fabb5))
* report the inaccessible events feed through the nelm logger ([#713](https://github.com/werf/nelm/issues/713)) ([52bcdc9](https://github.com/werf/nelm/commit/52bcdc948f1d625926fefba4d3d24cc81b1fa210))
* resolve issues after conflicts ([d414ee7](https://github.com/werf/nelm/commit/d414ee7a2972ec38663203f52c6f55836debc20e))
* respect resource-policy skip-delete set on the live resource ([#729](https://github.com/werf/nelm/issues/729)) ([57f1772](https://github.com/werf/nelm/commit/57f1772f2328d46fcdf4179f7266c9cd99b9b16d))
* restore DENO_EMBED_ROOT for werf ([9b5af8d](https://github.com/werf/nelm/commit/9b5af8d8c453d76234095247b3f05e4fd57d86cb))
* restore network parallelism when building resource infos ([#708](https://github.com/werf/nelm/issues/708)) ([f10c001](https://github.com/werf/nelm/commit/f10c001f213055020e345e3ae3172b89027e656c))
* retry also on conversion webhooks unavailability ([7f5713b](https://github.com/werf/nelm/commit/7f5713b2721944e08e5f65e58a85d6a85c695289))
* retry on webhooks unavailable error ([#600](https://github.com/werf/nelm/issues/600)) ([ccde5a1](https://github.com/werf/nelm/commit/ccde5a15521e33010f4aebcc7059b7ca2c2dcc35))
* show actual error if webhook retries fail ([17a4604](https://github.com/werf/nelm/commit/17a460431ed09474064dd4f1b23b29d6ef915f02))
* simpler sorting for resources ([55bc462](https://github.com/werf/nelm/commit/55bc4628d79e77d9fc5a82cee24d293aeb50ddcd))
* skippable untouched resources check for progress reporter ([#704](https://github.com/werf/nelm/issues/704)) ([0c56110](https://github.com/werf/nelm/commit/0c56110973d345fdb3d3ee49e0d03c587472333a))
* switch managed-services.deckhouse.io readiness tracking to Available only ([#700](https://github.com/werf/nelm/issues/700)) ([2c15572](https://github.com/werf/nelm/commit/2c1557279a98ce0fb17fe0c5849d27bea453af3f))
* tracking absence for release namespace deletion ([#571](https://github.com/werf/nelm/issues/571)) ([ed6e23e](https://github.com/werf/nelm/commit/ed6e23e80acd1a88f2aac4a25b0124535b1c5a45))
* use v3 util for Chart.yaml load ([1e1068f](https://github.com/werf/nelm/commit/1e1068f13d2401dca4ec7396d2fb17948e33e3b6))


### Miscellaneous Chores

* release 2.0.0-alpha.1 ([f01be4d](https://github.com/werf/nelm/commit/f01be4d5c50ed4cb4f1e1ce4950022332bc7b214))

## [1.31.0](https://github.com/werf/nelm/compare/v1.30.4...v1.31.0) (2026-09-18)


### Features

* **action:** return rendered resources from ReleaseInstall ([#718](https://github.com/werf/nelm/issues/718)) ([312d2f2](https://github.com/werf/nelm/commit/312d2f269472a50c73d89edae914e0b051c73f3f))
* expose operation graph in progress report ([#717](https://github.com/werf/nelm/issues/717)) ([7bf3d70](https://github.com/werf/nelm/commit/7bf3d70bca9f8bdae578b3faf92f31fec9137578))

## [1.30.4](https://github.com/werf/nelm/compare/v1.30.3...v1.30.4) (2026-09-14)


### Bug Fixes

* prevent panic when release deletion fails ([#715](https://github.com/werf/nelm/issues/715)) ([4820837](https://github.com/werf/nelm/commit/482083796e57e5ce9faefb18223776bb32ca7e59))
* report the inaccessible events feed through the nelm logger ([#713](https://github.com/werf/nelm/issues/713)) ([52bcdc9](https://github.com/werf/nelm/commit/52bcdc948f1d625926fefba4d3d24cc81b1fa210))

## [1.30.3](https://github.com/werf/nelm/compare/v1.30.2...v1.30.3) (2026-09-11)


### Bug Fixes

* optimize memory usage of release list ([#711](https://github.com/werf/nelm/issues/711)) ([2a19028](https://github.com/werf/nelm/commit/2a19028ca850bd431b5f85f524ded52e0888caef))

## [1.30.2](https://github.com/werf/nelm/compare/v1.30.1...v1.30.2) (2026-09-07)


### Bug Fixes

* optimize plan building for large releases ([#709](https://github.com/werf/nelm/issues/709)) ([aba6e3a](https://github.com/werf/nelm/commit/aba6e3a7874d957ee1b43eb8669cafa44f3f9c3e))
* restore network parallelism when building resource infos ([#708](https://github.com/werf/nelm/issues/708)) ([f10c001](https://github.com/werf/nelm/commit/f10c001f213055020e345e3ae3172b89027e656c))
* skippable untouched resources check for progress reporter ([#704](https://github.com/werf/nelm/issues/704)) ([0c56110](https://github.com/werf/nelm/commit/0c56110973d345fdb3d3ee49e0d03c587472333a))

## [1.30.1](https://github.com/werf/nelm/compare/v1.30.0...v1.30.1) (2026-08-26)


### Bug Fixes

* switch managed-services.deckhouse.io readiness tracking to Available only ([#700](https://github.com/werf/nelm/issues/700)) ([2c15572](https://github.com/werf/nelm/commit/2c1557279a98ce0fb17fe0c5849d27bea453af3f))

## [1.30.0](https://github.com/werf/nelm/compare/v1.29.1...v1.30.0) (2026-08-20)


### Features

* add LintMode in chart render options and pass it to the Helm engine ([#695](https://github.com/werf/nelm/issues/695)) ([f5cff5a](https://github.com/werf/nelm/commit/f5cff5ada8b94b2c7cac0c023b861e894517b607))

## [1.29.1](https://github.com/werf/nelm/compare/v1.29.0...v1.29.1) (2026-08-11)


### Bug Fixes

* noop resources sent to legacyprogressreporter too ([cb25490](https://github.com/werf/nelm/commit/cb254907c5499a7c47f5034e7797aeeb64f828b8))

## [1.29.0](https://github.com/werf/nelm/compare/v1.28.0...v1.29.0) (2026-08-11)


### Features

* add case-insensitive-condition-tracking feature gate ([3d2d2d0](https://github.com/werf/nelm/commit/3d2d2d0bdfaa69ec64383ec7829ee351712758a0))
* track managed-services.deckhouse.io resources ([2dc75a3](https://github.com/werf/nelm/commit/2dc75a38f2b05c4cf6c7a66e92e2c018d7756c0f))

## [1.28.0](https://github.com/werf/nelm/compare/v1.27.2...v1.28.0) (2026-08-03)


### Features

* add feat gate to own deckhouse-controller fields ([6092c11](https://github.com/werf/nelm/commit/6092c11447c48613b98a647a861186febc432a18))

## [1.27.2](https://github.com/werf/nelm/compare/v1.27.1...v1.27.2) (2026-07-23)


### Bug Fixes

* optimize `release get` ([6707d35](https://github.com/werf/nelm/commit/6707d353c5ab1f3dc0c01c9c3fb074564d76b047))

## [1.27.1](https://github.com/werf/nelm/compare/v1.27.0...v1.27.1) (2026-07-22)


### Bug Fixes

* don't block deploy when Helm managed fields reconstruction hits incompatible historical manifest ([b684451](https://github.com/werf/nelm/commit/b684451bcb4689225c96589fecec53753d886481))

## [1.27.0](https://github.com/werf/nelm/compare/v1.26.2...v1.27.0) (2026-07-21)


### Features

* add --lookup-resources flag for offline lookup in render/lint commands ([#657](https://github.com/werf/nelm/issues/657)) ([a984242](https://github.com/werf/nelm/commit/a984242ee37ecc17dfa711450102955ed571a907))
* add option `LegacyNoReleaseLock` to install/uninstall/rollback actions ([#656](https://github.com/werf/nelm/issues/656)) ([da9a86a](https://github.com/werf/nelm/commit/da9a86ab9e1c2d9af5e33d469c888ba976ed29cf))
* explain required install with no planned resource changes ([cdbacfd](https://github.com/werf/nelm/commit/cdbacfdd1f06c3e4abaaeeb6d0e65992a0bb6966))
* explain required install with no planned resource changes ([#645](https://github.com/werf/nelm/issues/645)) ([cdbacfd](https://github.com/werf/nelm/commit/cdbacfdd1f06c3e4abaaeeb6d0e65992a0bb6966))


### Bug Fixes

* create release namespace under strict RBAC, `--no-create-namespace` flag ([#662](https://github.com/werf/nelm/issues/662)) ([3d389ef](https://github.com/werf/nelm/commit/3d389efe5cbc46a514af521f9072075f538acf68))

## [1.26.2](https://github.com/werf/nelm/compare/v1.26.1...v1.26.2) (2026-07-16)


### Bug Fixes

* `werf.io/deploy-dependency` didn't work if no readiness operation in plan or if `namespace=releasens` ([4c9dd90](https://github.com/werf/nelm/commit/4c9dd90629b9e49563f74773c6df41ae504e23c6))

## [1.26.1](https://github.com/werf/nelm/compare/v1.26.0...v1.26.1) (2026-07-06)


### Bug Fixes

* `werf.io/resource-policy` should only respect skip-delete from live ([ddfb620](https://github.com/werf/nelm/commit/ddfb620f23e2caae4c27c44bb85ebd4f82f0c4db))

## [1.26.0](https://github.com/werf/nelm/compare/v1.25.3...v1.26.0) (2026-07-03)


### Features

* add `werf.io/resource-policy` annotation ([5a2517f](https://github.com/werf/nelm/commit/5a2517f7c0817716f0686de8fa26e97f23c95609))

## [1.25.3](https://github.com/werf/nelm/compare/v1.25.2...v1.25.3) (2026-06-24)


### Bug Fixes

* HelmCompatibleTracking mode should allow annotations override ([6c7e6f4](https://github.com/werf/nelm/commit/6c7e6f429c37126160f0bb657904966ef4bef618))

## [1.25.3](https://github.com/werf/nelm/compare/v1.25.2...v1.25.3) (2026-06-24)


### Bug Fixes

* HelmCompatibleTracking mode should allow annotations override ([6c7e6f4](https://github.com/werf/nelm/commit/6c7e6f429c37126160f0bb657904966ef4bef618))

## [1.25.2](https://github.com/werf/nelm/compare/v1.25.1...v1.25.2) (2026-06-23)


### Bug Fixes

* increase default webhook retry timeout ([594eb86](https://github.com/werf/nelm/commit/594eb8622a7f7408d18d4618128d014e6110ed93))

## [1.25.1](https://github.com/werf/nelm/compare/v1.25.0...v1.25.1) (2026-06-23)


### Bug Fixes

* match more webhook errors to retry on them ([6f90689](https://github.com/werf/nelm/commit/6f9068971c32c9ed44d882e61405c935f73270a3))

## [1.25.0](https://github.com/werf/nelm/compare/v1.24.3...v1.25.0) (2026-06-18)


### Features

* add automatic deploy dependency detection for KEDA ScaledObjects ([#631](https://github.com/werf/nelm/issues/631)) ([6ccf7ec](https://github.com/werf/nelm/commit/6ccf7ec6c431394225c1bf6524fd18cf8022f1fd)), closes [#456](https://github.com/werf/nelm/issues/456)


### Bug Fixes

* hangs on very long pod log lines ([#638](https://github.com/werf/nelm/issues/638)) ([6e75224](https://github.com/werf/nelm/commit/6e75224d27d1ad2fef1620bbf10e72868ca9ca2b))
* no more "no match for resource kind" errors ([679e6ec](https://github.com/werf/nelm/commit/679e6ec795cc08823ef783e288c15ac5668b7e3b))
* retry also on conversion webhooks unavailability ([7f5713b](https://github.com/werf/nelm/commit/7f5713b2721944e08e5f65e58a85d6a85c695289))
* show actual error if webhook retries fail ([17a4604](https://github.com/werf/nelm/commit/17a460431ed09474064dd4f1b23b29d6ef915f02))

## [1.24.3](https://github.com/werf/nelm/compare/v1.24.2...v1.24.3) (2026-06-08)


### Bug Fixes

* autodetection of ServiceAccount dependencies for ClusterRoleBinding and RoleBinding resources ([#632](https://github.com/werf/nelm/issues/632)) ([e9ea5da](https://github.com/werf/nelm/commit/e9ea5da1e1ef7606979aab5a45ea058b48837476))
* make pods/controllers depend on rolebindings ([#634](https://github.com/werf/nelm/issues/634)) ([233e123](https://github.com/werf/nelm/commit/233e1232890bff0682ba9bb2c1638657aff17297))

## [1.24.2](https://github.com/werf/nelm/compare/v1.24.1...v1.24.2) (2026-06-04)


### Bug Fixes

* better error message when kube client request timed out ([dc11213](https://github.com/werf/nelm/commit/dc11213b4fa89a749b5f7c5fb1199c611d646484))
* close LegacyReportCh on action return ([#629](https://github.com/werf/nelm/issues/629)) ([78033c6](https://github.com/werf/nelm/commit/78033c656d87290b24c540ec292608bf3a21fb66))
* deploy ns on pre-pre-install stage ([#630](https://github.com/werf/nelm/issues/630)) ([816d8c1](https://github.com/werf/nelm/commit/816d8c1fbc9610609bfdc61084b3b0848606b20d))
* panic if channel for legacy progress reporter closed ([#618](https://github.com/werf/nelm/issues/618)) ([0e6945c](https://github.com/werf/nelm/commit/0e6945ce047c67c6e23a52de7ba06372ffcf383b))
* pass NoPodLogs to kubedog ([#622](https://github.com/werf/nelm/issues/622)) ([069609f](https://github.com/werf/nelm/commit/069609f63b214323d7ca1ebc9818e200818888ca))

## [1.24.1](https://github.com/werf/nelm/compare/v1.24.0...v1.24.1) (2026-04-29)


### Bug Fixes

* don't hard-fail on unsupported env vars ([7bc4769](https://github.com/werf/nelm/commit/7bc47694c107205e8519a82f21b65a4e88cc6e33))
* retry on webhooks unavailable error ([#600](https://github.com/werf/nelm/issues/600)) ([ccde5a1](https://github.com/werf/nelm/commit/ccde5a15521e33010f4aebcc7059b7ca2c2dcc35))

## [1.24.0](https://github.com/werf/nelm/compare/v1.23.2...v1.24.0) (2026-04-21)


### Features

* ability to init ts files with WerfRenderContext type ([#593](https://github.com/werf/nelm/issues/593)) ([4b90254](https://github.com/werf/nelm/commit/4b90254854087286ab615da8ace1381037ceca31))
* adopt `chart ts init` for werf ([#594](https://github.com/werf/nelm/issues/594)) ([671cf54](https://github.com/werf/nelm/commit/671cf545c12d6e05e4ce5d2dfac91ca01f1ac153))
* deno runtime for typescript ([#565](https://github.com/werf/nelm/issues/565)) ([942d8aa](https://github.com/werf/nelm/commit/942d8aad2341079757e2130fd5402106201bc9d6))

## [1.23.2](https://github.com/werf/nelm/compare/v1.23.1...v1.23.2) (2026-03-27)


### Bug Fixes

* goroutine leak in watch error channel consumer for ReleaseInstall, ReleaseUninstall and ReleaseRollback ([#585](https://github.com/werf/nelm/issues/585)) ([9fd804c](https://github.com/werf/nelm/commit/9fd804c04354eadc949dee88838bb5c42ad318b7))
* release had pending status after error instead of failed ([#587](https://github.com/werf/nelm/issues/587)) ([ead2882](https://github.com/werf/nelm/commit/ead28823369d9a011506b52da57c1a672d6aa90c))

## [1.23.1](https://github.com/werf/nelm/compare/v1.23.0...v1.23.1) (2026-03-23)


### Bug Fixes

* accidental removal of unknown resource field managers ([#580](https://github.com/werf/nelm/issues/580)) ([16b6e4c](https://github.com/werf/nelm/commit/16b6e4c6051e9bd696b20cbd0ee1917c619a8fbe))
* adopt managed fields after migration from helm to nelm ([#582](https://github.com/werf/nelm/issues/582)) ([b9a9895](https://github.com/werf/nelm/commit/b9a98951ca4988835e11b0ede77e424810da7409))
* pass option for yaml validator to allow duplicate map key ([#584](https://github.com/werf/nelm/issues/584)) ([cd34ead](https://github.com/werf/nelm/commit/cd34ead6f9a18ccbc99caf501d4d740a916cf0ef))

## [1.23.0](https://github.com/werf/nelm/compare/v1.22.0...v1.23.0) (2026-03-13)


### Features

* switch to goccy/go-yaml and improve parse error context ([#572](https://github.com/werf/nelm/issues/572)) ([826a6f7](https://github.com/werf/nelm/commit/826a6f789be40b5a3f1cd9b877d8a41057e71ce9))


### Bug Fixes

* --set-root-json not working ([08c8522](https://github.com/werf/nelm/commit/08c852246d1253dc9d5557be30a01e6ffc49dbbc))
* print engine.Render() result on debug level ([#570](https://github.com/werf/nelm/issues/570)) ([9a7591e](https://github.com/werf/nelm/commit/9a7591e58b8329ebdaa3471e926ee68f5dabd265))
* tracking absence for release namespace deletion ([#571](https://github.com/werf/nelm/issues/571)) ([ed6e23e](https://github.com/werf/nelm/commit/ed6e23e80acd1a88f2aac4a25b0124535b1c5a45))

## [1.22.0](https://github.com/werf/nelm/compare/v1.21.0...v1.22.0) (2026-02-18)


### Features

* `--set-root-json` flag ([#563](https://github.com/werf/nelm/issues/563)) ([697eed6](https://github.com/werf/nelm/commit/697eed6dd07cd5800fbb93da069db1e60e682a5b))
* add plan freezing support ([#564](https://github.com/werf/nelm/issues/564)) ([4bda483](https://github.com/werf/nelm/commit/4bda483d34eb2c81a24b1ad1e11ddd0eb5cc97c0))
* automatically detect dependencies between resources on deletion ([#549](https://github.com/werf/nelm/issues/549)) ([22cd6a7](https://github.com/werf/nelm/commit/22cd6a73b85c8375dcbf272cc6293384208b023a))
* werf giterminism for typescript charts ([#553](https://github.com/werf/nelm/issues/553)) ([2b6de4b](https://github.com/werf/nelm/commit/2b6de4b552ef70900aab21486df1570f5c4330b6))

## [1.21.0](https://github.com/werf/nelm/compare/v1.20.1...v1.21.0) (2026-02-04)


### Features

* Add TypeScript chart rendering support ([00ef36a](https://github.com/werf/nelm/commit/00ef36a34c1d7a7dd5efb9c44e3b90efd6815cf7))
* annotation `werf.io/delete-dependency-<id>` ([#539](https://github.com/werf/nelm/issues/539)) ([a0009f4](https://github.com/werf/nelm/commit/a0009f4d43259da6aecd968023dfcfc36be4bd95))
* enhanced local resource validation ([#545](https://github.com/werf/nelm/issues/545)) ([53505d1](https://github.com/werf/nelm/commit/53505d1c4ef6b32b1d57b2aa0d7d73471d5285e8))
* implement resource validation against api spec ([#530](https://github.com/werf/nelm/issues/530)) ([870efeb](https://github.com/werf/nelm/commit/870efeb9a5e3490f0251de305cc2e668c408d94b))
* webhook configuration deploy dependency ([#538](https://github.com/werf/nelm/issues/538)) ([dcb818b](https://github.com/werf/nelm/commit/dcb818bfa4c86dee60eea4900b3396a7fe6832bf))


### Bug Fixes

* deploy/delete deps try to connect to later stages ([#557](https://github.com/werf/nelm/issues/557)) ([3823686](https://github.com/werf/nelm/commit/3823686e7a0d5919c4f769e66470ab124cf45ccf))
* few fixes for typescript in charts ([#550](https://github.com/werf/nelm/issues/550)) ([d6b4b29](https://github.com/werf/nelm/commit/d6b4b29671d70c4596a53cb592752e16ab97e49a))
* major slowdown if node_modules in chart with TS enabled ([#558](https://github.com/werf/nelm/issues/558)) ([295d3e5](https://github.com/werf/nelm/commit/295d3e53763054f0045813b2f8979774ace0f7cc))

## [1.20.1](https://github.com/werf/nelm/compare/v1.20.0...v1.20.1) (2026-01-21)


### Bug Fixes

* add standalone pod tracking ([87958aa](https://github.com/werf/nelm/commit/87958aa932a33de4d682243481cca90d2678f117))
* add standalone pod tracking ([5c956f6](https://github.com/werf/nelm/commit/5c956f6ca1630078b7c8fb65f15f4827e0edc1b6))
* adjust service account managed fields ([#527](https://github.com/werf/nelm/issues/527)) ([7412d98](https://github.com/werf/nelm/commit/7412d9833744d3834c63a4a6315f4194203a456c))
* force adoption always on ([#534](https://github.com/werf/nelm/issues/534)) ([5d5a6ee](https://github.com/werf/nelm/commit/5d5a6eeed00bd099a4b8cd1fe78b8922b904d457))
* new patcher for Secret, which coverts stringData to data ([9435670](https://github.com/werf/nelm/commit/94356704b6ee8b9a9440cd45ded889a0a22437c0))
* new patcher for Secret, which coverts stringData to data ([40e0b36](https://github.com/werf/nelm/commit/40e0b3638e2110fc83492513af4035d5cb4a7309))

## [1.20.0](https://github.com/werf/nelm/compare/v1.19.1...v1.20.0) (2025-12-23)


### Features

* `NELM_FEAT_MORE_DETAILED_EXIT_CODE_FOR_PLAN=true` to return exit code 3 on "no resource changes, but must install release" if `--exit-code` ([#515](https://github.com/werf/nelm/issues/515)) ([d24f926](https://github.com/werf/nelm/commit/d24f9262926b5a8fa39162bbd145b53034988f16))


### Bug Fixes

* panic in pre/post-delete hooks tracking ([#518](https://github.com/werf/nelm/issues/518)) ([f01de36](https://github.com/werf/nelm/commit/f01de366eaa93a92c556b1bb18350e25c7ba3976))

## [1.19.1](https://github.com/werf/nelm/compare/v1.19.0...v1.19.1) (2025-12-10)


### Bug Fixes

* docker hub creds might leak in pod events ([#510](https://github.com/werf/nelm/issues/510)) ([8f8d7b4](https://github.com/werf/nelm/commit/8f8d7b4991e780e6aba1687f694495f2a8bed001))
* logs stop showing after 4 hours ([#508](https://github.com/werf/nelm/issues/508)) ([9d31303](https://github.com/werf/nelm/commit/9d313034adba7c3fd6c6358d04212ed8293d9e2c))

## [1.19.0](https://github.com/werf/nelm/compare/v1.18.1...v1.19.0) (2025-12-10)


### Features

* `werf.io/log-regex-skip` and `werf.io/log-regex-skip-for-<container>` annotations ([#506](https://github.com/werf/nelm/issues/506)) ([ced6487](https://github.com/werf/nelm/commit/ced6487db92603b8cdbca9154bd64779b56c32a2))


### Bug Fixes

* panic if apiserver connection lost ([#507](https://github.com/werf/nelm/issues/507)) ([d9db36b](https://github.com/werf/nelm/commit/d9db36b837e41d34548e475bb6f866093faec163))

## [1.18.1](https://github.com/werf/nelm/compare/v1.18.0...v1.18.1) (2025-12-08)


### Bug Fixes

* hooks cleaned up too early ([#503](https://github.com/werf/nelm/issues/503)) ([f9986dd](https://github.com/werf/nelm/commit/f9986ddfdd556ce6ccacc1b3b7ad87626d084ea1))
* inherit `deckhouse-controller` managed fields ([0116483](https://github.com/werf/nelm/commit/0116483ae15553394a4fd7a0e82721fb613fff2d))
* revert: inherit `deckhouse-controller` managed fields ([c3dd378](https://github.com/werf/nelm/commit/c3dd3788de561b297becef68c15aacc5ceb3011b))

## [1.18.0](https://github.com/werf/nelm/compare/v1.17.2...v1.18.0) (2025-11-25)


### Features

* `--delete-propagation` and `werf.io/delete-propagation` ([79e448e](https://github.com/werf/nelm/commit/79e448ea313057605494ce1062370c02f1e4b20c))


### Bug Fixes

* `plan` shows nothing if only tracking ops in plan ([bd36c0e](https://github.com/werf/nelm/commit/bd36c0e83492e15343eef0fd522997aac89a0b4f))
* remove `null` keys from manifests now only on `NELM_FEAT_CLEAN_NULL_FIELDS=true` ([f1c9a36](https://github.com/werf/nelm/commit/f1c9a360aa17b78345ecd9d4d1bcb9ac8f554eba))

## [1.17.2](https://github.com/werf/nelm/compare/v1.17.1...v1.17.2) (2025-11-17)


### Bug Fixes

* panics if logboek context not initialized ([0e0ea90](https://github.com/werf/nelm/commit/0e0ea9049efef95ae996cf4cc1095f7ec84a2a6c))
* show verbose diffs by default like before ([5d32927](https://github.com/werf/nelm/commit/5d329275339cf4dd516b5ee3faa3d0f1eba9ab33))

## [1.17.1](https://github.com/werf/nelm/compare/v1.17.0...v1.17.1) (2025-11-13)


### Bug Fixes

* `panic: interface conversion: plan.OperationConfig` ([df9709c](https://github.com/werf/nelm/commit/df9709c2bba64ba7214520a0c673d1d0d5f8b124))
* new release created even if no changes ([15db0fe](https://github.com/werf/nelm/commit/15db0fec382651b3289f4ad2162c2425afb55d6e))
* null or empty fields might fail resource deploys ([f990fc1](https://github.com/werf/nelm/commit/f990fc1135e5e2c214670f1e432d4666cb8bd79b))

## [1.17.0](https://github.com/werf/nelm/compare/v1.16.1...v1.17.0) (2025-11-10)


### Features

* `--release-info-annotation` and `--release-labels` for `rollback` ([3ea8ef4](https://github.com/werf/nelm/commit/3ea8ef4cb18cbe1518d383910d4dce41f62113c4))


### Bug Fixes

* bad handling of context cancellation in install ([fbdbc62](https://github.com/werf/nelm/commit/fbdbc629c70fc3718c7f550913e00f4dd9b7ee1e))
* canceled operations not displayed in the end of deployment ([7ffed4a](https://github.com/werf/nelm/commit/7ffed4a3bce904162f881e383d3ea2eb8b5ca7ba))
* empty Release.Info.First(Last)Deployed ([cf23ebb](https://github.com/werf/nelm/commit/cf23ebb29de758e702695f1a8dbdb132662786a2))
* error `unable to acquire lock` if install to new namespace ([79a51d5](https://github.com/werf/nelm/commit/79a51d593d90a85b7060b87b9d40640b14dd24d2))

## [1.16.1](https://github.com/werf/nelm/compare/v1.16.0...v1.16.1) (2025-11-06)


### Bug Fixes

* failures in init containers of Jobs ignored ([68bf839](https://github.com/werf/nelm/commit/68bf839ce5fd129442000127077e1af3ce362e3e))
* version 0.0.0 ([16455d7](https://github.com/werf/nelm/commit/16455d7e88eb951f509a641ac4533d03553ab0b6))
* webhooks not readying ([55c46af](https://github.com/werf/nelm/commit/55c46afac355f04e100ca3a3892bdde59aee1df4))

## [1.16.0](https://github.com/werf/nelm/compare/v1.15.1...v1.16.0) (2025-10-24)


### Features

* chart repo connection flags `--chart-repo-basic-password`, `--chart-repo-basic-username`, `--chart-repo-ca`, `--chart-repo-cert`, `--chart-repo-key`, `--chart-repo-pass-creds`, `--chart-repo-request-timeout`, `--chart-repo-url` ([e6d1d7c](https://github.com/werf/nelm/commit/e6d1d7c22f5d508b1aae3e936eef1c622161e668))
* flag `--extra-apiversions` for "lint/render" ([e6d1d7c](https://github.com/werf/nelm/commit/e6d1d7c22f5d508b1aae3e936eef1c622161e668))
* flags `--no-notes` for "install/rollback" ([e6d1d7c](https://github.com/werf/nelm/commit/e6d1d7c22f5d508b1aae3e936eef1c622161e668))
* flags `--save-graph-to`, `--release-info-annotations`, `--release-labels` for "plan" ([e6d1d7c](https://github.com/werf/nelm/commit/e6d1d7c22f5d508b1aae3e936eef1c622161e668))
* flags `--set-json`, `--set-literal`, `--provenance-keyring`, `--provenance-strategy`, `--templates-allow-dns`, `--runtime-labels`, `--release-storage-sql-connection` ([e6d1d7c](https://github.com/werf/nelm/commit/e6d1d7c22f5d508b1aae3e936eef1c622161e668))
* k8s connection flags `--kube-auth-password`, `--kube-auth-provider`, `--kube-auth-provider-config`, `--kube-auth-username`, `--kube-ca-data`, `--kube-cert`, `--kube-cert-data`, `--kube-context-cluster`, `--kube-context-user`, `--kube-impersonate-group`, `--kube-impersonate-uid`, `--kube-impersonate-user`, `--kube-key`, `--kube-key-data`, `--kube-proxy-url`, `--kube-request-timeout`, `--kube-token-path` ([e6d1d7c](https://github.com/werf/nelm/commit/e6d1d7c22f5d508b1aae3e936eef1c622161e668))
* lots of new cli flags ([e6d1d7c](https://github.com/werf/nelm/commit/e6d1d7c22f5d508b1aae3e936eef1c622161e668))


### Bug Fixes

* improve blind apply reason in `plan` ([a5ff9d3](https://github.com/werf/nelm/commit/a5ff9d310b5bf073770a2e54bcf5048cd092f4b7))

## [1.15.1](https://github.com/werf/nelm/compare/v1.15.0...v1.15.1) (2025-10-22)


### Bug Fixes

* correct release planning ([b34f6c1](https://github.com/werf/nelm/commit/b34f6c120ffadee06528e8d5fb5d9ac9fdaf9234))
* error `undefined: helmdownloader.VerificationStrategyString` ([a5299cb](https://github.com/werf/nelm/commit/a5299cbd494a041d769b7786a839216d3b68ccb4))
* no Auth Provider found for name "" ([f4ca24c](https://github.com/werf/nelm/commit/f4ca24c70ec6393ca9762e67ca0219838b5f945c))
* panic `unknown VerificationStrategyString value` ([f4ca24c](https://github.com/werf/nelm/commit/f4ca24c70ec6393ca9762e67ca0219838b5f945c))
* panic if failure/rollback plan fails ([778fa3f](https://github.com/werf/nelm/commit/778fa3fa4f8d4e43e01e6eb971ba829f5111d56b))

## [1.15.0](https://github.com/werf/nelm/compare/v1.14.1...v1.15.0) (2025-10-20)


### Features

* option `--set-runtime-json` ([948a502](https://github.com/werf/nelm/commit/948a502971ec9468a041a1725cfc666019769b70))


### Bug Fixes

* error `too many arguments in call to chartutil.ToRenderValues` ([cd349f3](https://github.com/werf/nelm/commit/cd349f36e00c23e51eb30e6182c31617156ed7ab))
* invalid `helm.sh/hook` causes panic in `render` ([802708f](https://github.com/werf/nelm/commit/802708f0fab524e2aed4461752e9df979833ac4d))
* unnecessary resource/release updates ([138faeb](https://github.com/werf/nelm/commit/138faebb6511d5be541f6f80eec6992ebbbf79c9))

### [1.14.1](https://www.github.com/werf/nelm/compare/v1.14.0...v1.14.1) (2025-10-16)


### Bug Fixes

* broken diffs with `object:` in `plan` ([97fceea](https://www.github.com/werf/nelm/commit/97fceeaba5e8bda53d87d40e80bb8d838ba74bc3))
* improve diffs in `plan` output ([90fd841](https://www.github.com/werf/nelm/commit/90fd841a5e4b0ce23812cd7120499ef43038d8d5))
* improve output of experimental `release list` ([902b6d9](https://www.github.com/werf/nelm/commit/902b6d9e1dd8cc07dd72e855d89a550a9e5b4078))

## [1.14.0](https://www.github.com/werf/nelm/compare/v1.13.2...v1.14.0) (2025-10-16)


### Features

* ability to use werf.io/delete-policy: before-creation-if-immutable annotation in case of field is immutable error ([e6b648f](https://www.github.com/werf/nelm/commit/e6b648f4d965b371b30e7cc8c9a672f5f591493c))
* option `--no-final-tracking` ([439cd63](https://www.github.com/werf/nelm/commit/439cd63bc2c036476b3ec46a8c516ea9e1a8c411))
* option `--no-remove-manual-changes` from the cluster resources ([ce489f3](https://www.github.com/werf/nelm/commit/ce489f3332a7918572094592dde0a39654039cf5))
* recreate non-hook Jobs on `field is immutable` by default ([4b2521f](https://www.github.com/werf/nelm/commit/4b2521f22321be9ce89568748973fb98bf489430))

### [1.13.2](https://www.github.com/werf/nelm/compare/v1.13.1...v1.13.2) (2025-10-13)


### Bug Fixes

* panic in `release plan install` ([f682b8d](https://www.github.com/werf/nelm/commit/f682b8da6f97812b6b24d8d2636b6a6e4a181b6b))

### [1.13.1](https://www.github.com/werf/nelm/compare/v1.13.0...v1.13.1) (2025-10-09)


### Bug Fixes

* `plan` panic and json diffs instead of yaml ([737cd51](https://www.github.com/werf/nelm/commit/737cd518132070c05f088cb314ae9645e48fa3fb))
* git-go security vulnerability ([80ae9d3](https://www.github.com/werf/nelm/commit/80ae9d3c2d7e92c473fd5db8bf44d2f9789a6b42))

## [1.13.0](https://www.github.com/werf/nelm/compare/v1.12.2...v1.13.0) (2025-10-08)


### Features

* `release plan install` options `--diff-context-lines`, `--show-insignificant-diffs`, `--show-sensitive-diffs`, `--show-verbose-crd-diffs`, `--show-verbose-diffs` ([fc1dd5d](https://www.github.com/werf/nelm/commit/fc1dd5d4aa1d4c310ae930121ccf77267ab130a6))
* major refactor, `werf.io/delete-policy`, `werf.io/ownership`, `werf.io/deploy-on` and more ([07d21f7](https://www.github.com/werf/nelm/commit/07d21f7e5e54653919bd46d429ead86272770540))

### [1.12.2](https://www.github.com/werf/nelm/compare/v1.12.1...v1.12.2) (2025-08-15)


### Bug Fixes

* release namespace deletes after stopping being part of a release ([2bba22b](https://www.github.com/werf/nelm/commit/2bba22bf08f5e14f8b5851e23ab16425698d17d6))

### [1.12.1](https://www.github.com/werf/nelm/compare/v1.12.0...v1.12.1) (2025-08-14)


### Bug Fixes

* error `"werf.io/show-logs-only-for-containers", expected integer value` ([209bd1c](https://www.github.com/werf/nelm/commit/209bd1c5ae9201426cb047435cec2fdaf5cfae48))

## [1.12.0](https://www.github.com/werf/nelm/compare/v1.11.0...v1.12.0) (2025-08-13)


### Features

* display logs only from 1 replica by default (configured with annotation `werf.io/show-logs-only-for-number-of-replicas`) ([47072bf](https://www.github.com/werf/nelm/commit/47072bf102d4a366f3ee00bed07182296c4cece8))

## [1.11.0](https://www.github.com/werf/nelm/compare/v1.10.0...v1.11.0) (2025-08-08)


### Features

* greatly decrease Kubernetes apiserver load ([7afe7ad](https://www.github.com/werf/nelm/commit/7afe7ad1b5a9ec0b3c5301f5d51b82d5d51f947e))


### Bug Fixes

* panic "rules file not valid" ([075b8e0](https://www.github.com/werf/nelm/commit/075b8e0f658ce708d140c4c07a6668b74bb6ec21))
* panic "validate rules file" ([6bb4e3b](https://www.github.com/werf/nelm/commit/6bb4e3b43b8582a08584b588cd0d7babf88819c8))

## [1.10.0](https://www.github.com/werf/nelm/compare/v1.9.0...v1.10.0) (2025-08-01)


### Features

* add `werf.io/log-regex-skip` annotation ([3da6610](https://www.github.com/werf/nelm/commit/3da6610d05c5e2baaf14756d7835f2ed13693ccf))
* **deploy, tracking:** update kubedog to track prometheus resources ([5e7dc4a](https://www.github.com/werf/nelm/commit/5e7dc4adbffc53058871878dff797c1033fc692f))


### Bug Fixes

* extra and some secret values wrongly propagated to subcharts ([8ffa419](https://www.github.com/werf/nelm/commit/8ffa419578757452d5d78e5064c7a3469af78fde))

## [1.9.0](https://www.github.com/werf/nelm/compare/v1.8.0...v1.9.0) (2025-07-29)


### Features

* **action/release:** ignore pod's logs using NoLogs option ([77e7fb1](https://www.github.com/werf/nelm/commit/77e7fb1dcd5485085cad8dd147e8691da4ba502c))
* **cli:** release install, release rollback and release uninstall should have --no-pod-logs option ([#386](https://www.github.com/werf/nelm/issues/386)) ([b186537](https://www.github.com/werf/nelm/commit/b1865375b4140948f73b7acb2bc2cbc760cbaaeb))


### Bug Fixes

* non-successful release revisions since last successful never cleaned up ([9dc59d8](https://www.github.com/werf/nelm/commit/9dc59d82d2ddb81c90fda24b9ff660a3eafe2816))

## [1.8.0](https://www.github.com/werf/nelm/compare/v1.7.2...v1.8.0) (2025-07-11)


### Features

* werf.io/sensitive-paths annotation and WERF_FEAT_FIELD_SENSITIVE featgate ([#364](https://www.github.com/werf/nelm/issues/364)) ([e3f9798](https://www.github.com/werf/nelm/commit/e3f97984dbb8dc3a13e186284f49b72efc9943f4))


### Bug Fixes

* leaking goroutines during tracking ([1c1be03](https://www.github.com/werf/nelm/commit/1c1be031e43311e015be06fc4ed07c46ec785fe2))
* logs from libraries still showed by default ([c6b3928](https://www.github.com/werf/nelm/commit/c6b39287b0c132b324b7d9ff26b43d769dc6bce9))

### [1.7.2](https://www.github.com/werf/nelm/compare/v1.7.1...v1.7.2) (2025-07-10)


### Bug Fixes

* no logs displayed ([39a92da](https://www.github.com/werf/nelm/commit/39a92da4f64195e02933b6f4fec105ae91d7409d))

### [1.7.1](https://www.github.com/werf/nelm/compare/v1.7.0...v1.7.1) (2025-07-10)


### Bug Fixes

* hide libraries logs unless log level is debug ([69dc532](https://www.github.com/werf/nelm/commit/69dc5325dda560e8bf57c953297faee30a4dde85))
* improve context cancellation handling ([b2b5b93](https://www.github.com/werf/nelm/commit/b2b5b936e097ecc9dae68366ce25e8ff165f53f9))

## [1.7.0](https://www.github.com/werf/nelm/compare/v1.6.0...v1.7.0) (2025-06-18)


### Features

* `--force-adoption` to disable release annotations checks ([b1dd851](https://www.github.com/werf/nelm/commit/b1dd8519a41ae7862880d752b01ef73dc2284e60))
* expose release labels in `release get` ([471c999](https://www.github.com/werf/nelm/commit/471c999a7a47fc738366f0143fa5d824e874a4cf))

## [1.6.0](https://www.github.com/werf/nelm/compare/v1.5.0...v1.6.0) (2025-06-09)


### Features

* include_debug/tpl_debug/printf_debug/dump_debug and detailed template errors ([ee22873](https://www.github.com/werf/nelm/commit/ee228734f5cc48341d3659bc3b32bfc3f6bcea72))

## [1.5.0](https://www.github.com/werf/nelm/compare/v1.4.1...v1.5.0) (2025-06-04)


### Features

* `NELM_FEAT_PREVIEW_V2` feature gate ([f7ad0ab](https://www.github.com/werf/nelm/commit/f7ad0abc92c5b1462e56ddf13a037752c755278e))
* native `release list` command ([ff9e1f0](https://www.github.com/werf/nelm/commit/ff9e1f089ea9099cd3a874592a69595f988167f4))
* native `release uninstall` command ([4d85484](https://www.github.com/werf/nelm/commit/4d854849446a233c4a08515570313a8777bf6c1b))


### Bug Fixes

* show stack traces with `NELM_FEAT_PERIODIC_STACK_TRACES=true` ([20310db](https://www.github.com/werf/nelm/commit/20310db2290a42d229a807c17e1352d23911cfeb))

### [1.4.1](https://www.github.com/werf/nelm/compare/v1.4.0...v1.4.1) (2025-05-23)


### Bug Fixes

* improve values handling; add more trace logs ([358855f](https://www.github.com/werf/nelm/commit/358855febc657cb326076efae9ac225698b7a253))

## [1.4.0](https://www.github.com/werf/nelm/compare/v1.3.0...v1.4.0) (2025-05-14)


### Features

* `--no-install-crds` for `release install/plan` ([efc22bc](https://www.github.com/werf/nelm/commit/efc22bca73d07af229c351ca74f3e29ebb571f44))
* `--print-values` option for `release get` ([f41f615](https://www.github.com/werf/nelm/commit/f41f615b3917da22d333d6d588b7b7adf2f9505e))
* `--release-labels` option for `release install` ([9b20bc0](https://www.github.com/werf/nelm/commit/9b20bc0c63e8651ce3cd728fcf9d8d471da12652))
* `--timeout` option for `release install/rollback/uninstall/plan` ([d563296](https://www.github.com/werf/nelm/commit/d563296ac4866f3d9ec0030308acb7f9ef20211a))


### Bug Fixes

* disallow unknown NELM_FEAT_.* env vars ([7e25a16](https://www.github.com/werf/nelm/commit/7e25a16f5f0c40d94308c77d18cad5cee31d5194))

## [1.3.0](https://www.github.com/werf/nelm/compare/v1.2.2...v1.3.0) (2025-05-07)


### Features

* allow specifying remote charts in cli commands ([b21329c](https://www.github.com/werf/nelm/commit/b21329cb4cc745747b1f1979c27f2c60d35c526a))

### [1.2.2](https://www.github.com/werf/nelm/compare/v1.2.1...v1.2.2) (2025-04-30)


### Bug Fixes

* improve log color detection ([9728f02](https://www.github.com/werf/nelm/commit/9728f021b369aa46bb1fbe70dff41461a5c003a5))

### [1.2.1](https://www.github.com/werf/nelm/compare/v1.2.0...v1.2.1) (2025-04-25)


### Bug Fixes

* `release plan` shows insignificant changes for no reason ([66d500b](https://www.github.com/werf/nelm/commit/66d500b65bc4042456589a09c6ab777529a92424))

## [1.2.0](https://www.github.com/werf/nelm/compare/v1.1.5...v1.2.0) (2025-04-23)


### Features

* enable colors by default in some popular CI systems ([d3aa7b8](https://www.github.com/werf/nelm/commit/d3aa7b82f911418be846982e4e05b71206eae308))


### Bug Fixes

* Buildah reexec sets wrong HOME dir ([4eb656e](https://www.github.com/werf/nelm/commit/4eb656e82a8ba38b4228cf7a80449f297211255b))
* default kubeconfig not used on empty string kubeconfigpath action option ([ffc2132](https://www.github.com/werf/nelm/commit/ffc21329922511721326ce0b3201a56c4a3201d3))

### [1.1.5](https://www.github.com/werf/nelm/compare/v1.1.4...v1.1.5) (2025-04-14)


### Bug Fixes

* chart dir path and revision options/arguments to some commands ignored ([591b60f](https://www.github.com/werf/nelm/commit/591b60f1b96dac65d58cfa960e1ab3c1a04636f2))

### [1.1.4](https://www.github.com/werf/nelm/compare/v1.1.3...v1.1.4) (2025-04-11)


### Bug Fixes

* allow `werf.io/sensitive: false` for Secrets ([53665fd](https://www.github.com/werf/nelm/commit/53665fd3b9a218dc2e67fb69df4ffb0803f5022e))
* possible panic in tracking flux canary resource ([c6861bf](https://www.github.com/werf/nelm/commit/c6861bf5391b60d392cb648a1a482c23b489e72e))

### [1.1.3](https://www.github.com/werf/nelm/compare/v1.1.2...v1.1.3) (2025-04-11)


### Bug Fixes

* `nelm version` shows `0.0.0` ([5d79185](https://www.github.com/werf/nelm/commit/5d79185823cce4dfa94dbb72137d63542b648e11))

### [1.1.2](https://www.github.com/werf/nelm/compare/v1.1.1...v1.1.2) (2025-04-10)


### Bug Fixes

* error if `$KUBECONFIG` has multiple files; major rework of K8s client setup ([5291873](https://www.github.com/werf/nelm/commit/5291873189c30d1dbfcde22a16cba968929a0ebe))

### [1.1.1](https://www.github.com/werf/nelm/compare/v1.1.0...v1.1.1) (2025-03-31)


### Bug Fixes

* make `info` log level less verbose ([0de72ff](https://www.github.com/werf/nelm/commit/0de72ffd693a8d9d129f149599f26b09e5de3b49))
* wrong `nelm version` output ([176ba60](https://www.github.com/werf/nelm/commit/176ba6056427d4cfac0ce356899dbd0feed6b949))

## [1.1.0](https://www.github.com/werf/nelm/compare/v1.0.0...v1.1.0) (2025-03-24)


### Features

* `--release-info-annotations` for `release install`, exposed in `release get` ([e563a61](https://www.github.com/werf/nelm/commit/e563a61ee1bc9aa42e0c932d464375588b80774d))


### Bug Fixes

* calling invalid cli commands sometimes returns 0 exit code ([571a87c](https://www.github.com/werf/nelm/commit/571a87c2f6afd50aca5e046b50b6395fa4e73c27))

## 1.0.0 (2025-03-20)


### Features

* `SecretKeyRotate` action ([c01298a](https://www.github.com/werf/nelm/commit/c01298ae45f1277739d94d1913b4b8a8e34e5896))
* add `chart dependency update` command ([70ab11c](https://www.github.com/werf/nelm/commit/70ab11c8ddb74e5323c725928921c9a0b336c757))
* add `chart download/upload/archive commands` ([e783327](https://www.github.com/werf/nelm/commit/e7833270e94d727ef5e10a755296501222edc8ae))
* add `chart lint` command and `Lint` action ([5672c82](https://www.github.com/werf/nelm/commit/5672c826fdd9108f85468b0352a0612027e50bcf))
* add `chart secret file encrypt/decrypt/edit` commands ([65d7127](https://www.github.com/werf/nelm/commit/65d7127282d00670c82103444faf4c6556e2f4b0))
* add `chart secret key create/rotate` commands ([5979513](https://www.github.com/werf/nelm/commit/59795138959fac111fe2c40dd64e966c7ea25657))
* add `chart secret values-file encrypt/decrypt/edit commands`, move some secrets code from werf to pkg/secret ([39777c6](https://www.github.com/werf/nelm/commit/39777c6c3c51f0c8914caab9ac025bd27f479918))
* add `release get` command and `Get` action ([bb496ee](https://www.github.com/werf/nelm/commit/bb496eee781f07b911188c32a4643f011d84b081))
* add `release history` command ([df782af](https://www.github.com/werf/nelm/commit/df782af1c60cf35bf91182e6c0d59a261146c977))
* add `release list` command ([1474b81](https://www.github.com/werf/nelm/commit/1474b81e7feb448d0ddffc576c4deb2ab500664d))
* add `release rollback` command ([4af458b](https://www.github.com/werf/nelm/commit/4af458b9ec4393c8069bc3e6ce6b9da6417bb1d1))
* add `repo add/remove/update/login/logout` commands ([e917b65](https://www.github.com/werf/nelm/commit/e917b655a96c1080031cc7b31eac3202dc31fb52))
* add `Rollback` action ([eb4ee7f](https://www.github.com/werf/nelm/commit/eb4ee7fe9714a586230ff57f0aba10e1e7f49d48))
* add `SecretFileDecrypt/Encrypt/Edit` actions ([a25566a](https://www.github.com/werf/nelm/commit/a25566ad0323593248a628ecb240665ae149e389))
* add `SecretKey` option to actions ([10edcbd](https://www.github.com/werf/nelm/commit/10edcbd1e2b3fe535eef87e5ead0a330f9585018))
* add `SecretKeyCreate` action ([f75fd09](https://www.github.com/werf/nelm/commit/f75fd09810624f6bd275ed17db809a73fe3c2b9a))
* add `SecretValuesDecrypt` action ([94b17f8](https://www.github.com/werf/nelm/commit/94b17f8930b2233ccee9866fd5e93acbf6639196))
* add `SecretValuesFileEdit` action ([500abad](https://www.github.com/werf/nelm/commit/500abad987924f77434d4fdffe79be987b745d14))
* add `SecretValuesFileEncrypt` action ([42bc967](https://www.github.com/werf/nelm/commit/42bc96776b5fbaa4804957888ad72ba8e0916c4e))
* add `version` command ([cf9a441](https://www.github.com/werf/nelm/commit/cf9a44188c7a9cf343fa00f115868a36fa8679d1))
* add `werf.io/sensitive` annotation ([7840c7c](https://www.github.com/werf/nelm/commit/7840c7c7ec6301165c7a395aa844893804f5708e))
* add Dockerfile for nelm CLI build and deployment ([05f9e3b](https://www.github.com/werf/nelm/commit/05f9e3b6b73cafda623e425750bdfc21e6211f9d))
* add first original `chart dependency update` Helm command ([47f774b](https://www.github.com/werf/nelm/commit/47f774b62eaa980b6ae2f1801c80da77c0cf57ba))
* add flag description wrapping in --help ([34ccf2f](https://www.github.com/werf/nelm/commit/34ccf2fbad64c5e994d8abed1c850930a3c8b661))
* add more kube auth options to actions ([b6e439d](https://www.github.com/werf/nelm/commit/b6e439d8945d50196a491ccf6e1127cb9facc3f3))
* add optional Chart.yaml fallbacks for name/apiVersion/version/appVersion if missing ([a6ce234](https://www.github.com/werf/nelm/commit/a6ce234fd2b225ef248039303919abbe561df829))
* add Plan() action ([a86117f](https://www.github.com/werf/nelm/commit/a86117ff52d33ed0db6cb2af9842a9e502831d75))
* add Printer for new Dynamic Tracker ([a4337b0](https://www.github.com/werf/nelm/commit/a4337b05047b9ae21f2ff6e61c636b70e4cf52da))
* add public Deploy() action ([5176060](https://www.github.com/werf/nelm/commit/5176060adb8391dc08a35c370533f4ebd62b3ef6))
* add release differ ([96e8d25](https://www.github.com/werf/nelm/commit/96e8d253aceaea36b619b014c3aeba4120e7ceba))
* add Render() action ([79d212e](https://www.github.com/werf/nelm/commit/79d212e4c8c838eb114d99c8fc964d0519981cff))
* add some missing options to all cli commands ([ce826b9](https://www.github.com/werf/nelm/commit/ce826b97f9d29d1b67858e8400f195947f0a777f))
* add Uninstall() action ([77e9158](https://www.github.com/werf/nelm/commit/77e91583e28efa41642200d359f1855af629cade))
* allow processing resources without cluster access ([e300250](https://www.github.com/werf/nelm/commit/e300250fbfda29626e614b843abe5ad9ade1ece9))
* caching for kubernetes GET requests ([293ca66](https://www.github.com/werf/nelm/commit/293ca6662b2c3cd143d123527592413cc71b9efd))
* change cli commands layout and rename actions ([ca201e7](https://www.github.com/werf/nelm/commit/ca201e719754d01676d06c7fa7c260e10dd7de2e))
* change DeletePropagationPolicy from Auto to Foreground ([67f4598](https://www.github.com/werf/nelm/commit/67f459816b6be9bbe0ddb058001e9193a36ef666))
* change some cli options ([6e9cabe](https://www.github.com/werf/nelm/commit/6e9cabee8beb13fc1debbb3a51c9ad5a0367ef91))
* colorize `chart render` output ([17ab583](https://www.github.com/werf/nelm/commit/17ab583dbd2af1b22587aa4b325eb6a0df9498c7))
* colorize `release get` command output ([03c521d](https://www.github.com/werf/nelm/commit/03c521d532d4a9a21342a7015307e04b84e69fad))
* colorize `version` command output, refactor syntax highlighting ([3c87b6c](https://www.github.com/werf/nelm/commit/3c87b6c53a2ab230eda5fff2fe37ab94ff39ab11))
* complete rework of managed fields handling + minor fixes ([13d672d](https://www.github.com/werf/nelm/commit/13d672d35ed9accf68f3a364df4eeac763c01855))
* deploy plan changes printing, improved logging ([df454a0](https://www.github.com/werf/nelm/commit/df454a0960dc5ebc3ba546e9ed6de0f2aad7cfe4))
* **deps:** update Kubedog and Helm 3 ([4ac00b8](https://www.github.com/werf/nelm/commit/4ac00b85158ff0eecba958d28ef7bdcc2906cb3f))
* detailed exit code option for planner ([ab09d6c](https://www.github.com/werf/nelm/commit/ab09d6c4b4decf48772a4ab04cc4767411d549ef))
* enhance nelm CLI with new chart and release management commands ([01a670e](https://www.github.com/werf/nelm/commit/01a670e5a91f3f523d545291a4d1712694f6122e))
* expose deployable resources from resource processor ([9b36985](https://www.github.com/werf/nelm/commit/9b369857a2e214d4d45074dc2e8cd1141979cae8))
* ExternalSecret CR tracking works again ([247bf72](https://www.github.com/werf/nelm/commit/247bf7209a0a35f63f35669524627ded4b637bdb))
* group options in --help ([aa48edf](https://www.github.com/werf/nelm/commit/aa48edf113bb9085b5769b21833087caaa92642a))
* helm new deploy core v2 ([52b5648](https://www.github.com/werf/nelm/commit/52b56489ede3350013b3ae0b0a9554ec6e4616f2))
* hide sensitive Secret's diff ([7211e3c](https://www.github.com/werf/nelm/commit/7211e3cc98ef62c7c07dbfa6a29dd6dfad8e7598))
* implement nelm CLI with core commands and update README ([a553eeb](https://www.github.com/werf/nelm/commit/a553eeb3d8664937c7e79ade1af30334da891590))
* improve --help structure and formatting ([e903aa1](https://www.github.com/werf/nelm/commit/e903aa19610b198c1122fa920eaeb5d7c5794055))
* improve log coloring ([4351445](https://www.github.com/werf/nelm/commit/43514453dca18f45a631efebaff61639e34139c4))
* make env vars in --help more readable ([a54faa9](https://www.github.com/werf/nelm/commit/a54faa94fc3d9b1f13c54b076a812558c4c9bfaa))
* make Kube QPS and Burst limits configurable ([5b5426e](https://www.github.com/werf/nelm/commit/5b5426ee1f3ff707b254010abe3e6599ca400757))
* migrate to new kubedog dynamic tracker ([71c8ae0](https://www.github.com/werf/nelm/commit/71c8ae0fbdccc6dd56e97fcb6e18e22f5127aa7f))
* new `werf.io/deploy-dependency-<name>` annotation ([8d464f9](https://www.github.com/werf/nelm/commit/8d464f9dbbe640f2ac63a277dfea46a6c9368a1c))
* new experimental deploy engine ([d770963](https://www.github.com/werf/nelm/commit/d7709634e2c6477d3cf4b76743c99c68ebabb61f))
* print templated manifests when they are invalid with debug logging enabled ([1d995b5](https://www.github.com/werf/nelm/commit/1d995b5d58ce3a0d5a6b3c69fd7a65f41d262c2e))
* priority sorting, improved formatting and grouping for commands lists in `--help` ([a5732c8](https://www.github.com/werf/nelm/commit/a5732c8b7f544b9d686a3bafe1a3b06bd48f5fff))
* remade all cli flags for all commands ([ab77a18](https://www.github.com/werf/nelm/commit/ab77a182136392eaea08eca8b2ca80197e4801d9))
* remove excessive operations summary ([95e0c82](https://www.github.com/werf/nelm/commit/95e0c829d74a03d5b9b69b85126534866c92469f))
* remove mentions about Nelm being experimental and update README.md ([164d465](https://www.github.com/werf/nelm/commit/164d4655f5785900349d3165bff28b7baea3b532))
* rename `chart archive` command to `chart pack` ([8e2c3af](https://www.github.com/werf/nelm/commit/8e2c3af5fd6936cdea563b29b1b7b58c83487cb9))
* replace --debug with --log-level ([80b5d07](https://www.github.com/werf/nelm/commit/80b5d076fc9fe5b88b70d70bdc00a963adf0d7f0))
* rework CLI ([f7b518a](https://www.github.com/werf/nelm/commit/f7b518ab1a80b5dd573a138afc181d8451f18c82))
* set cli flags via env vars and refactor flag management ([2f428bb](https://www.github.com/werf/nelm/commit/2f428bb9058034e84adf42326aa38f983edc0541))
* skip removal of resources with missing/incorrect release annotations and labels ([5a39613](https://www.github.com/werf/nelm/commit/5a3961384b1f79153c588ab60c5bdd5ba5da7ea5))
* stable resource sorting everywhere ([ea2d973](https://www.github.com/werf/nelm/commit/ea2d973eb0a7483d0d21b7530b6a7d8e44bec599))
* update/sync all dependencies to github.com/werf/werf ([fa47525](https://www.github.com/werf/nelm/commit/fa47525cc8f3560dffc3dcfa17b011bcaada0f43))
* use improved custom syntax highlight theme for logs ([8c558a3](https://www.github.com/werf/nelm/commit/8c558a3135a6486f1d58d3ba5b74a032ebcca301))


### Bug Fixes

* "no matches for kind" when deploying CR for CRD from crds/ ([8df83c8](https://www.github.com/werf/nelm/commit/8df83c8c385741ec432bda896bcf040d400f8e2a))
* `--color-mode` doesn't work in `chart render` command ([348d3b3](https://www.github.com/werf/nelm/commit/348d3b3b4786f14cddeaf73a24a0e5416a58ce9d))
* `$HOME is not defined` and `function werf_secret_file not defined` ([f60246d](https://www.github.com/werf/nelm/commit/f60246d5ac1c2cac3882ebad2d78c780df9b1d3a))
* `SecretFileEdit` action `TempDirPath` option had no default ([b562db1](https://www.github.com/werf/nelm/commit/b562db11e712353421b9811230b94993ac072fcb))
* add `--log-level` to `version` command ([aa3ab9c](https://www.github.com/werf/nelm/commit/aa3ab9cdffcdaf7e36998722984fb1b4c15fef6a))
* add chart, log, errors packages ([a23b192](https://www.github.com/werf/nelm/commit/a23b19272fc32bfd8de5916bbc5be9c035017e4b))
* add global `actionLock` due to actions not be thread-safe ([12131b7](https://www.github.com/werf/nelm/commit/12131b781be14ea1ff5a8586bf065691f1a3129e))
* add History api ([d6045a8](https://www.github.com/werf/nelm/commit/d6045a8c8a667e6d3fb9beb93072a12b10a0b1e3))
* add info about options allowed values to `--help` ([96f92aa](https://www.github.com/werf/nelm/commit/96f92aa41defbd35ea49e3e67ea7654673daa935))
* add new "skipped" release status ([ce428fe](https://www.github.com/werf/nelm/commit/ce428fed20de736a72667938c19aebf004e0fcd0))
* allow empty helm.sh/hook-delete-policy and werf.io/delete-policy ([e3d1326](https://www.github.com/werf/nelm/commit/e3d132667d3369afea720f8de0f08d508daf3834))
* broken release manifests ([d002c72](https://www.github.com/werf/nelm/commit/d002c724f0bc3c4e583ce4ff341b53248956a9e4))
* cannot deep copy *annotation.AnnotationReplicasOnCreation ([77f475f](https://www.github.com/werf/nelm/commit/77f475f7c7207073da2919b4828745435c0dc1c0))
* change default log levels for all actions ([da4a0a2](https://www.github.com/werf/nelm/commit/da4a0a25efde9d2153fd41cc9525dbb589625320))
* change default log levels for all commands ([7f0e29a](https://www.github.com/werf/nelm/commit/7f0e29a106fe37d30a9ce144903b3e0a01b34903))
* change package name to github repo ([26f2d6a](https://www.github.com/werf/nelm/commit/26f2d6a0089d634764b336ecc6ffbd8865636a7f))
* change package name to github repo /2 ([314e6b9](https://www.github.com/werf/nelm/commit/314e6b925ac5fc2bd064063e955c786bfebbb092))
* change params to comma-separated in `werf.io/deploy-dependency-...` anno ([8fccfc8](https://www.github.com/werf/nelm/commit/8fccfc8f2787cdc6e843a72ac6572d8be43bb4f3))
* claim ownership of kubectl edit'ed fields ([321c57e](https://www.github.com/werf/nelm/commit/321c57ebb3df986f3bd06c362897a51d7158f504))
* CLI build fails with `undefined: releaseNameStub` ([67a1fd3](https://www.github.com/werf/nelm/commit/67a1fd3dbdc060f66c1ad3faf9bcb3b4f2dab3e6))
* colorize warnings and errors ([84cf471](https://www.github.com/werf/nelm/commit/84cf4718cd29202da22f0c3299aa6ddb0cf36d04))
* corrupted revision number in errors ([755a223](https://www.github.com/werf/nelm/commit/755a223dd61f5cd427359ed7e76e97e63510da50))
* cosmetics ([c7f020d](https://www.github.com/werf/nelm/commit/c7f020db9c51c8eb910abde9e8dc172982292cd1))
* cosmetics ([ce9fb45](https://www.github.com/werf/nelm/commit/ce9fb45c75a9f970620682833ec440201c9eb244))
* decouple pkgs from resource classes, refactor tracker and waiter ([ea441e1](https://www.github.com/werf/nelm/commit/ea441e17a7f824842faba2a0937738825408c318))
* dependencies could not find Apply vertices ([e3cf591](https://www.github.com/werf/nelm/commit/e3cf591249f5b61af75c5571893fadff2cd0554a))
* dependency between ClusterRoleBinding in non-release namespace and ClusterRole not detected ([30a4791](https://www.github.com/werf/nelm/commit/30a4791a4b0e493c52c61abaa6cbbbbb2bdd903d))
* deploy graph cycle if same external dependency on multiple resources ([befda66](https://www.github.com/werf/nelm/commit/befda663807b905c691350da6f6812f8c89f428d))
* deploy release builder to History api ([33e4685](https://www.github.com/werf/nelm/commit/33e4685d8e6c5588f3a203b3ba5aee47069a6609))
* deployable general resources not patching correctly ([62caec7](https://www.github.com/werf/nelm/commit/62caec77fae62e85c52c0824357b7f6e80125cb9))
* differ dry-run apply from real apply in logs ([d2c6df5](https://www.github.com/werf/nelm/commit/d2c6df52ce9fa84dffc01f8465903b5414c78387))
* disable rendering of subchart notes by default ([14c2fa9](https://www.github.com/werf/nelm/commit/14c2fa9d0e2549e1de7e03840d84360d7d54611b))
* divide by zero error if 0 deployable resources ([7a4126c](https://www.github.com/werf/nelm/commit/7a4126c80b3f52e89d7bc40ee978de8c5ddf8121))
* do not create internal dependency if pointing field is empty string ([17cd652](https://www.github.com/werf/nelm/commit/17cd652a42851a9f8ad5c1d9615935b09bbf1590))
* embeed Lists transformer into resource processor ([1800d8f](https://www.github.com/werf/nelm/commit/1800d8fe7e0f9f45a308c5d243e4c6db16e33395))
* engine v2 fixes ([72c09fd](https://www.github.com/werf/nelm/commit/72c09fdfa6fc32ef1fded41bba3e13968b3e4c82))
* env vars ignored for required cli options ([658820a](https://www.github.com/werf/nelm/commit/658820ad4d50129dd57b5e479babbff52296a268))
* error message 'annotation ... not found, must be set to ""' ([3cc6d4f](https://www.github.com/werf/nelm/commit/3cc6d4fe31c8477ddde1acc5dcb9bca7e16d2130))
* errors count in progress report not updating ([6a14413](https://www.github.com/werf/nelm/commit/6a14413815d6fde40dcb7e18c199b2609585d71c))
* External Secret CR readying when CR has no status ([b7cbcc8](https://www.github.com/werf/nelm/commit/b7cbcc831b5d7ce2b7b9494dd72b53304c1146ff))
* failure on first revision ([ac4845b](https://www.github.com/werf/nelm/commit/ac4845bb508c41c8688dea385aaf7730da15093d))
* field adoption didn't work if live resource up to date ([606e0df](https://www.github.com/werf/nelm/commit/606e0dfebe3dde191375a7cda0d19df210a9fd76))
* fix debug, fix noactivitytimeout for hooks ([c56bea9](https://www.github.com/werf/nelm/commit/c56bea9799eb72e213a11da86b89ce777703b934))
* fix links in release message ([3691943](https://www.github.com/werf/nelm/commit/3691943ff4489ee1f26a7c53e8205effa8da81c7))
* get deployable resources race condition, improve GET caching ([9f802d5](https://www.github.com/werf/nelm/commit/9f802d59a3e4bdccfb7f95e78d0a27693f8f48bc))
* get rid of kubedog module replace ([50a8e59](https://www.github.com/werf/nelm/commit/50a8e5975110390a7211eff3048460d894c3a800))
* hangs on panic during operation execution ([fea8447](https://www.github.com/werf/nelm/commit/fea84476ba7c1cce1c3cf4a53236085fa02c2a9c))
* helm debug logs printed on info level ([f738a22](https://www.github.com/werf/nelm/commit/f738a22187d575bba51934206c469fd5ad6780f0))
* helm hooks with multiple pre/post conditions always skipped ([0a4ad9b](https://www.github.com/werf/nelm/commit/0a4ad9bfe766c70e389871a8498e9f6aabefebac))
* hide CRDs create diffs from plan ([c3d9bcb](https://www.github.com/werf/nelm/commit/c3d9bcbc5a53e1430ace7da56c53b39f1c126e6a))
* hooks run twice ([1cece09](https://www.github.com/werf/nelm/commit/1cece097a4aabf3554a2612f0284f8020a0231a3))
* ignore error "Additional property werf is not allowed" ([9a8bbc0](https://www.github.com/werf/nelm/commit/9a8bbc0eb393b2d8454307ad06cc0dc71c16f3c5))
* ignore resource API Version in its ID ([5d786ea](https://www.github.com/werf/nelm/commit/5d786eab011cc0ec839fbca3682eb5885422d87a))
* improve logging ([b405dfc](https://www.github.com/werf/nelm/commit/b405dfcb0177166e9ed6611b8c2be51423b169ec))
* initial resource status should be "unknown" instead of "created" ([b1ce7af](https://www.github.com/werf/nelm/commit/b1ce7afcc889f39709ba39f265812fdc4c30d181))
* initialize Nelm as a package ([2a206e3](https://www.github.com/werf/nelm/commit/2a206e3b5da6189fcf7259510a1d7648b7422cff))
* invalid labels/annotations silently remove all user labels/annotations for the resource ([215b579](https://www.github.com/werf/nelm/commit/215b579edc81f7a17281bbecf24fd68affdd521c))
* Jobs not failing on errors ([85bdffb](https://www.github.com/werf/nelm/commit/85bdffbd25042522e25987eb94377c82d1848863))
* **locker:** replace panic with error and add details for lost lease case ([e553a09](https://www.github.com/werf/nelm/commit/e553a093de7bf6d40103152e8376a078570c89a0))
* minimize DeepCopying while processing resources ([72347ab](https://www.github.com/werf/nelm/commit/72347abf6ad25e3fbcb70c1561dde59b86205b29))
* minor cli and action api changes ([a351452](https://www.github.com/werf/nelm/commit/a35145244385d1e23a2913dd7c9f2b5ae929f8c9))
* missing filepath for hooks ([e5188c9](https://www.github.com/werf/nelm/commit/e5188c960ff984aa1f26799e1701f5063c23b745))
* multiple delete policies ignored ([82d624e](https://www.github.com/werf/nelm/commit/82d624e2313a382360a164468a5d75deac5ea5ae))
* new "resource" package, will replace "resource" and "annotation" ([7565cc3](https://www.github.com/werf/nelm/commit/7565cc3823b3c7e43285e2283809186c651b26cb))
* no need for field-manager to be configurable ([2addfc9](https://www.github.com/werf/nelm/commit/2addfc93c9ebd544a04e6aa4ab4cff667fe5c1f5))
* no need for field-manager to be configurable /2 ([27b50f0](https://www.github.com/werf/nelm/commit/27b50f0510047bb370822a5b828c10a5838a00e4))
* no need for field-manager to be configurable /3 ([eb9955f](https://www.github.com/werf/nelm/commit/eb9955f23cb619ff970efdbe98293106906e2998))
* no resources deleted in uninstall if pre-delete hook present ([5f1da12](https://www.github.com/werf/nelm/commit/5f1da12ae8b05a52646ee8a09da1ca527bcf1710))
* numerous bugs in new flag handling ([cf8884e](https://www.github.com/werf/nelm/commit/cf8884e16e0e0580ea9de0f7c1a700f5dc92f864))
* occasional panics on logging ([a36c897](https://www.github.com/werf/nelm/commit/a36c89719aaaa1545348a3b9f42759f9993d765d))
* panic connecting internal dependencies ([4818eaf](https://www.github.com/werf/nelm/commit/4818eaf95d2772523b3873e615edcecde3969917))
* panic if replicas null ([303f19a](https://www.github.com/werf/nelm/commit/303f19a133005d837a54745853b7e21e1b663614))
* panic in `release deploy` ([c4947d3](https://www.github.com/werf/nelm/commit/c4947d322fd037eaf9b5ae18a2e6f5a6313ecb23))
* panic in auto internal deps when invalid manifest ([b60fbcc](https://www.github.com/werf/nelm/commit/b60fbccc32fe0a590bedafe88eecc8702ab9d9eb))
* panic with external-dependency namespace annotation ([98f3b27](https://www.github.com/werf/nelm/commit/98f3b272b887b1773b44923fd993ae8d60f5cd13))
* panic with werf.io/replicas-on-creation ([c229357](https://www.github.com/werf/nelm/commit/c2293575a97fadcd04be7fb47b89610da4b07a14))
* parallel GET/dry-APPLY finishing before results received ([e24a1ee](https://www.github.com/werf/nelm/commit/e24a1ee447782cae99c9847a755c3210acc9a285))
* plan build error not showed and deploy graph not saved ([55e3725](https://www.github.com/werf/nelm/commit/55e37254fdb7a09225a7c7ea22c075bdab33b87b))
* **plan:** `hidden sensitive output` message for Secrets even if no sensitive changes ([e6e7926](https://www.github.com/werf/nelm/commit/e6e7926fd144aa5f16439a5087b54baacda98ffd))
* process rollback hooks too ([6af6002](https://www.github.com/werf/nelm/commit/6af600236c67d4d96e3d67fbbf62a91f6816e2be))
* refactor Waiter API ([61695d9](https://www.github.com/werf/nelm/commit/61695d92f231c2fcbf6539f9f83eef2bf31360be))
* **refactor:** new Resource(s), Release, History, ResourcePreparer, KubeClient classes ([9e4dca4](https://www.github.com/werf/nelm/commit/9e4dca4ffdc4ca1773b24e93efd499fbbb0e1bd3))
* release namespace and hook never deleted (except recreation) ([42c9e85](https://www.github.com/werf/nelm/commit/42c9e85cf520362eb1e65e1824cb1bcffaaddf28))
* remove "..." from log messages ([ba0c9c8](https://www.github.com/werf/nelm/commit/ba0c9c852bd8ac740ea4c37bbb98284a43fe0c09))
* remove default stubs from --release-name and --namespace flags ([06ae5e1](https://www.github.com/werf/nelm/commit/06ae5e1f6519ee5d2d6320704a525f4e83cbf4f5))
* remove trailing space from NOTES.txt ([27e5085](https://www.github.com/werf/nelm/commit/27e508528e8d6c3d9095b202248d187cf8e52be3))
* removing chart values with null ([a630e78](https://www.github.com/werf/nelm/commit/a630e7887ba2d59489bcd5a952e8f53eaaa54737))
* replace strategic patch with merge patch ([38d3cbd](https://www.github.com/werf/nelm/commit/38d3cbdb1bbcbcb243e4fb7f0c8396342bc97e5c))
* resources always rendered in no cluster mode ([090b0d1](https://www.github.com/werf/nelm/commit/090b0d1494d39f06b70940ecd862f2052ffd1662))
* return plan even on build error ([46a88cd](https://www.github.com/werf/nelm/commit/46a88cd859d612f407a7550b2b4ead6126865a2e))
* rework release locking in Uninstall action ([ef471b6](https://www.github.com/werf/nelm/commit/ef471b6de46cfc3da464be6d9c7dadb60f750d0f))
* rollback plan error not showed ([7573580](https://www.github.com/werf/nelm/commit/757358010eed5b2d2ff5d56f58c776a0ac38ec48))
* round down columns width to be safe ([de630b1](https://www.github.com/werf/nelm/commit/de630b1be4a250dce8e319704d63a361ee1d449c))
* run `chart lint` in local mode by default ([f385ca7](https://www.github.com/werf/nelm/commit/f385ca77c49f0824f19eadcf7810c7f3a535f1b3))
* show "insignificant changes" in plan if filtered resource diff is ([5c3fba6](https://www.github.com/werf/nelm/commit/5c3fba6e712058be389281720a7e3716ca83c812))
* show live version instead of local for deleted resource diff ([a66fa53](https://www.github.com/werf/nelm/commit/a66fa53f7c15095ebf4b4c9d7effde6feb4a4691))
* simplify executing operations log output ([ed903da](https://www.github.com/werf/nelm/commit/ed903dafe84d5ad37d0da8de19d9dfec22492fd2))
* steal managed fields from any manager with prefix "werf" ([b780c05](https://www.github.com/werf/nelm/commit/b780c054b38d5cf6b92e6c3f74690cde3c19d344))
* switch to go 1.21 ([44e573a](https://www.github.com/werf/nelm/commit/44e573a5d8fe5a68c0feb01248fc3e567dad1ad9))
* tracking might hang with track-termination-mode "NonBlocking" ([c5759ee](https://www.github.com/werf/nelm/commit/c5759eecada45a3687f7db190f687db4d51c9ebb))
* trigger test release ([d0fe732](https://www.github.com/werf/nelm/commit/d0fe732b95e3527c88f974cffc48e4cb35d23524))
* trigger test release /2 ([077682e](https://www.github.com/werf/nelm/commit/077682e8a1802f2e44a20f2068ec6d9314f8c63d))
* twice-deployed pre AND post hooks ([d043cf1](https://www.github.com/werf/nelm/commit/d043cf1bab907b7cad69bc87fd6ca788470c664d))
* update all Go modules ([19e0cb5](https://www.github.com/werf/nelm/commit/19e0cb54756c08ec434095bf9d4d42a227877346))
* update helm and kubedog modules ([53edfcc](https://www.github.com/werf/nelm/commit/53edfccfc0c3b5deeeb06175d74759b9380ccb70))
* update helm dependency ([1398f4a](https://www.github.com/werf/nelm/commit/1398f4abaea750e135ca34eaa18125a46b25c4cb))
* update helm module ([6375703](https://www.github.com/werf/nelm/commit/6375703101bf30c3332125fe6aa9f7be00f7b9e2))
* update jsondiff module ([7009d6b](https://www.github.com/werf/nelm/commit/7009d6b92c5547cad64400f91961f256e8ade884))
* uppercase for STATE column in progress reports ([1647b36](https://www.github.com/werf/nelm/commit/1647b36d41813a4af7d4aafdd4600f4296814a7f))
* **wip:** new resource classes, new release class, history and ([0ef680f](https://www.github.com/werf/nelm/commit/0ef680fd888f248a0b08575427a8fd1bf58497a1))
