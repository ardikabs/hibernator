# Changelog

## [1.14.1](https://github.com/ardikabs/hibernator/compare/v1.14.0...v1.14.1) (2026-12-31)


### 🧹 Miscellaneous

* **charts:** release 1.14.0 ([#264](https://github.com/ardikabs/hibernator/issues/264)) ([ebf9537](https://github.com/ardikabs/hibernator/commit/ebf953703947c1572744afa3c73c6a33d1fb5a19))
* **deps:** bump js-yaml and @redocly/openapi-core in /ui ([#266](https://github.com/ardikabs/hibernator/issues/266)) ([b4ed7ff](https://github.com/ardikabs/hibernator/commit/b4ed7fff0f63ec2e5a4299ec4577cb88a8e45709))

## [1.14.0](https://github.com/ardikabs/hibernator/compare/v1.13.0...v1.14.0) (2026-12-31)


### ✨ Features

* **webui:** add activity notifications, audit trail, and bundled Valkey support ([#261](https://github.com/ardikabs/hibernator/issues/261)) ([2f28a42](https://github.com/ardikabs/hibernator/commit/2f28a424ff627e41545ac2d7427375403013e577))


### 🧹 Miscellaneous

* **deps-dev:** bump minimatch from 11.0.18 to 11.0.31 in /ui ([#259](https://github.com/ardikabs/hibernator/issues/259)) ([7a44ceb](https://github.com/ardikabs/hibernator/commit/7a44cebb741f14571cdf787dac87e63fbb7d1831))
* **deps:** address dependabot findings ([#260](https://github.com/ardikabs/hibernator/issues/260)) ([a0586e0](https://github.com/ardikabs/hibernator/commit/a0586e022a5a0af7f8db8b8de3f4d06428e8655c))
* **deps:** bump pymdown-extensions from 10.21.2 to 11.0.1 in /website ([#258](https://github.com/ardikabs/hibernator/issues/258)) ([01c432f](https://github.com/ardikabs/hibernator/commit/01c432fbe35967896e644ab85fbbd74ffaa13a4d))

## [v1.13.0](https://github.com/ardikabs/hibernator/compare/v1.12.0...v1.13.0) (2026-12-26)

### ✨ Features

* runner reliability and webui exception UX ([#251](https://github.com/ardikabs/hibernator/issues/251))
* **notification:** include cost savings projection and realization in notifications ([#253](https://github.com/ardikabs/hibernator/issues/253))
* **revert:** support mid-hibernation and suspended rollback with CLI/UI guidance ([#256](https://github.com/ardikabs/hibernator/issues/256))

### 🐛 Bug Fixes

* forward CostSummary in dispatcher and polish Slack/Telegram cost formatting ([#255](https://github.com/ardikabs/hibernator/issues/255))
* clear stale restored annotation on re-hibernation and preserve baseline state across partial awake overrides ([#254](https://github.com/ardikabs/hibernator/issues/254))

### 🧹 Miscellaneous

* refresh brand icons, clean up removed extend references, and drop docs/user-journey ([#250](https://github.com/ardikabs/hibernator/issues/250))

## [v1.12.0](https://github.com/ardikabs/hibernator/compare/v1.11.0...v1.12.0) (2026-12-24)

### ✨ Features

* **exception:** add awake type, deprecate suspend, remove extend, and fix disabled target override UI ([#247](https://github.com/ardikabs/hibernator/issues/247))


### BREAKING CHANGE

ScheduleException type "extend" has been removed; use "replace" instead. Type "suspend" is deprecated in favor of "awake".

## [v1.11.0](https://github.com/ardikabs/hibernator/compare/v1.10.0...v1.11.0) (2026-12-23)

### ✨ Features

* **ui:** show next scheduled transition and timeline/upcoming shortcuts on plan detail ([#244](https://github.com/ardikabs/hibernator/issues/244))
* **ui:** allow delegating authentication to an external auth proxy ([#242](https://github.com/ardikabs/hibernator/issues/242))

### 🐛 Bug Fixes

* **ui:** serve favicon and touch icons under asset prefix ([#243](https://github.com/ardikabs/hibernator/issues/243))


## [v1.10.0](https://github.com/ardikabs/hibernator/compare/v1.9.1...v1.10.0) (2026-12-15)

### ✨ Features

* cost-model specification for cost rate card ([#239](https://github.com/ardikabs/hibernator/issues/239))

### 🐛 Bug Fixes

* **ui:** add info hints to cost savings cards ([#238](https://github.com/ardikabs/hibernator/issues/238))


## [v1.9.1](https://github.com/ardikabs/hibernator/compare/v1.9.0...v1.9.1) (2026-12-14)


### 🐛 Bug Fixes

* **ui:** clearer cost projection panel and aligned schedule panel ([#236](https://github.com/ardikabs/hibernator/issues/236))


## [v1.9.0](https://github.com/ardikabs/hibernator/compare/v1.8.3...v1.9.0) (2026-12-14)

### ✨ Features

* add best-effort AWS cost projection across executors, API, and Web UI ([#233](https://github.com/ardikabs/hibernator/issues/233))
* **webui:** add pagination and chunked lazy loading for status board, connectors, and exceptions ([#232](https://github.com/ardikabs/hibernator/issues/232))


## [v1.8.3](https://github.com/ardikabs/hibernator/compare/v1.8.2...v1.8.3) (2026-12-09)

### 🐛 Bug Fixes

* **ui:** use searchable comboboxes for selects backed by live data ([#230](https://github.com/ardikabs/hibernator/issues/230))


## [v1.8.2](https://github.com/ardikabs/hibernator/compare/v1.8.1...v1.8.2) (2026-12-09)

### 🐛 Bug Fixes

* report consumed wakeup restore data as Restored instead of Degraded ([#228](https://github.com/ardikabs/hibernator/issues/228))


## [v1.8.1](https://github.com/ardikabs/hibernator/compare/v1.8.0...v1.8.1) (2026-12-07)


### 🐛 Bug Fixes

* table-driven API authz classification and rotating UI refresh sessions ([#226](https://github.com/ardikabs/hibernator/issues/226))


## [v1.8.0](https://github.com/ardikabs/hibernator/compare/v1.8.0-rc.3...v1.8.0) (2026-12-05)

### ✨ Features

* add Web UI (Hibernator Console) ([#223](https://github.com/ardikabs/hibernator/issues/223))
* configure runner Job resource profiles ([#222](https://github.com/ardikabs/hibernator/issues/222))
* [connector] probe only connectors used by active plans ([#218](https://github.com/ardikabs/hibernator/issues/218))

### 🧹 Miscellaneous

* move Annotations from wellknown/labels ([#221](https://github.com/ardikabs/hibernator/issues/221))

## [v1.8.0-rc.3](https://github.com/ardikabs/hibernator/compare/v1.8.0-rc.2...v1.8.0-rc.3) (2026-11-21)

### 🐛 Bug Fixes

* **connector:** own probe Jobs by the connector, in its namespace ([#219](https://github.com/ardikabs/hibernator/issues/219))


## [v1.8.0-rc.2](https://github.com/ardikabs/hibernator/compare/v1.8.0-rc.1...v1.8.0-rc.2) (2026-11-20)


### 🐛 Bug Fixes

* add owner reference for probing job ([#216](https://github.com/ardikabs/hibernator/issues/216))


## [v1.8.0-rc.1](https://github.com/ardikabs/hibernator/compare/v1.7.0...v1.8.0-rc.1) (2026-11-20)

### ✨ Features

* reconciler for connector (CloudProvider and K8SCluster) ([#212](https://github.com/ardikabs/hibernator/issues/212))

### 🧹 Miscellaneous

* bump all modules ([#213](https://github.com/ardikabs/hibernator/issues/213))

## [v1.7.0](https://github.com/ardikabs/hibernator/compare/v1.7.0-rc.5...v1.7.0) (2026-11-10)

### ✨ Features

* gen-cli-docs for CLI docs generator ([#209](https://github.com/ardikabs/hibernator/issues/209))


## [v1.7.0-rc.5](https://github.com/ardikabs/hibernator/compare/v1.7.0-rc.4...v1.7.0-rc.5) (2026-10-24)

### ✨ Features

* support ranging days for exception cli ([#205](https://github.com/ardikabs/hibernator/issues/205))

### 🐛 Bug Fixes

* exception create with dry-run for empty time ([#207](https://github.com/ardikabs/hibernator/issues/207))

### 🧹 Miscellaneous

* fix install-cli script ([#206](https://github.com/ardikabs/hibernator/issues/206))

## [v1.7.0-rc.4](https://github.com/ardikabs/hibernator/compare/v1.7.0-rc.3...v1.7.0-rc.4) (2026-10-01)

### ✨ Features

* subcommand for exception ([#203](https://github.com/ardikabs/hibernator/issues/203))

### 🐛 Bug Fixes

* intermittent e2e test Kind ([#200](https://github.com/ardikabs/hibernator/issues/200))


## [v1.7.0-rc.3](https://github.com/ardikabs/hibernator/compare/v1.7.0-rc.2...v1.7.0-rc.3) (2026-09-23)

### 🐛 Bug Fixes

* schedule exception status changed trigger hibernateplan ([#197](https://github.com/ardikabs/hibernator/issues/197))


## [v1.7.0-rc.2](https://github.com/ardikabs/hibernator/compare/v1.7.0-rc.1...v1.7.0-rc.2) (2026-09-13)

### ✨ Features

* cli restore import/export/prune and coverage for cli ([#195](https://github.com/ardikabs/hibernator/issues/195))
* implement real E2E test with AWS Emulator (Floci) ([#194](https://github.com/ardikabs/hibernator/issues/194))
* **schedule-exception:** support per-target overrides on suspend ([#193](https://github.com/ardikabs/hibernator/issues/193))


## [v1.7.0-rc.1](https://github.com/ardikabs/hibernator/compare/v1.6.5...v1.7.0-rc.1) (2026-08-28)

### ✨ Features

* revert operation ([#185](https://github.com/ardikabs/hibernator/issues/185))
* schedule exception with overrides ([#175](https://github.com/ardikabs/hibernator/issues/175))
* one-line installer bash script, and check for update support for cli ([#168](https://github.com/ardikabs/hibernator/issues/168))

### 🐛 Bug Fixes

* [exec/rds] graceful skip for invalid state ([#182](https://github.com/ardikabs/hibernator/issues/182))
* RDS executor handleShutdownAwaitCompletion missing callback and stale message ([#179](https://github.com/ardikabs/hibernator/issues/179))
* rds executor on handling pending failed ([#176](https://github.com/ardikabs/hibernator/issues/176))
* suspension during state selection ([#161](https://github.com/ardikabs/hibernator/issues/161))
* prevent concurrent map read/write when marking jobs stale ([#160](https://github.com/ardikabs/hibernator/issues/160))
* **scheduler:** cap suspend exception overnight windows at day boundary ([#187](https://github.com/ardikabs/hibernator/issues/187))

### 🧹 Miscellaneous

* transition to beads for issue tracking ([#174](https://github.com/ardikabs/hibernator/issues/174))

## [v1.6.5](https://github.com/ardikabs/hibernator/compare/v1.6.4...v1.6.5) (2026-08-19)

### 🐛 Bug Fixes

* **scheduler:** cap suspend exception overnight windows at day boundary ([#187](https://github.com/ardikabs/hibernator/issues/187))


## [v1.6.4](https://github.com/ardikabs/hibernator/compare/v1.6.3...v1.6.4) (2026-07-21)

### 🐛 Bug Fixes

* [exec/rds] graceful skip for invalid state ([#182](https://github.com/ardikabs/hibernator/issues/182))


## [v1.6.3](https://github.com/ardikabs/hibernator/compare/v1.6.2...v1.6.3) (2026-06-21)

### 🐛 Bug Fixes

* RDS executor handleShutdownAwaitCompletion missing callback and stale message ([#179](https://github.com/ardikabs/hibernator/issues/179))


## [v1.6.2](https://github.com/ardikabs/hibernator/compare/v1.6.1...v1.6.2) (2026-06-19)

### 🐛 Bug Fixes

* rds executor on handling pending failed ([#176](https://github.com/ardikabs/hibernator/issues/176))


## [v1.6.1](https://github.com/ardikabs/hibernator/compare/v1.6.0...v1.6.1) (2026-05-23)

### 🧹 Miscellaneous

* [release/v1.6] hotfix ([#163](https://github.com/ardikabs/hibernator/issues/163))

## [v1.6.0](https://github.com/ardikabs/hibernator/compare/v1.5.0...v1.6.0) (2026-05-22)

### ✨ Features

* override-until and cli support ([#155](https://github.com/ardikabs/hibernator/issues/155))
* new TagSelector for AWS-related executors ([#151](https://github.com/ardikabs/hibernator/issues/151))
* add cache package and revamp notif ratelimit ([#146](https://github.com/ardikabs/hibernator/issues/146))
* implement caching for notification state ([#145](https://github.com/ardikabs/hibernator/issues/145))
* support ratelimiter with RPM ([#142](https://github.com/ardikabs/hibernator/issues/142))
* introduce ratelimiter for notification sink ([#140](https://github.com/ardikabs/hibernator/issues/140))
* make timestamp output to be local aware ([#135](https://github.com/ardikabs/hibernator/issues/135))
* revamp data model with Strategy pattern ([#131](https://github.com/ardikabs/hibernator/issues/131))
* handle pending state on exec/rds ([#129](https://github.com/ardikabs/hibernator/issues/129))
* introduce cycle id tracker in restore point for idempotency handling ([#128](https://github.com/ardikabs/hibernator/issues/128))
* cli restore subcommand with stale info ([#127](https://github.com/ardikabs/hibernator/issues/127))
* refactor restore data flow on runner ([#126](https://github.com/ardikabs/hibernator/issues/126))
* using keyedworker pool for notification handling ([#121](https://github.com/ardikabs/hibernator/issues/121))
* sink slack progression on delivery mode of thread ([#115](https://github.com/ardikabs/hibernator/issues/115))
* sink slack with custom delivery mode ([#114](https://github.com/ardikabs/hibernator/issues/114))
* sink slack with json format for blocks support ([#112](https://github.com/ardikabs/hibernator/issues/112))
* add new event for per target execution progress notification ([#107](https://github.com/ardikabs/hibernator/issues/107))
* implement HibernateNotification CRD feature ([#96](https://github.com/ardikabs/hibernator/issues/96))
* add Connector context to the notification payload ([#102](https://github.com/ardikabs/hibernator/issues/102))
* unifying validation webhook path ([#97](https://github.com/ardikabs/hibernator/issues/97))
* notification lifecycle processor and status callback ([#98](https://github.com/ardikabs/hibernator/issues/98))
* **cmd:** add notification subcommand ([#101](https://github.com/ardikabs/hibernator/issues/101))
* **executor:** propagate success execution message ([#100](https://github.com/ardikabs/hibernator/issues/100))

### 🐛 Bug Fixes

* idempotency handling for deletion-based executor (Karpenter) ([#154](https://github.com/ardikabs/hibernator/issues/154))
* add poke helper for updated timer ([#152](https://github.com/ardikabs/hibernator/issues/152))
* worker deadline and idle timer ([#150](https://github.com/ardikabs/hibernator/issues/150))
* use bigger retry attempts to align with send timeout ([#149](https://github.com/ardikabs/hibernator/issues/149))
* use LinearJitterBackoff and add retry max capacity ([#148](https://github.com/ardikabs/hibernator/issues/148))
* ensure idempotency and consistency in ratelimiter ([#144](https://github.com/ardikabs/hibernator/issues/144))
* implement ratelimit in transport level instead of operation ([#143](https://github.com/ardikabs/hibernator/issues/143))
* extend retry and timeout on dispatch during Send notification operation ([#139](https://github.com/ardikabs/hibernator/issues/139))
* ensure auth validation is coming from runner SA ([#138](https://github.com/ardikabs/hibernator/issues/138))
* [exec/workloadscaler] idempotency on shutdown ([#133](https://github.com/ardikabs/hibernator/issues/133))
* clarify between capturedAt and reportedAt on restore ([#134](https://github.com/ardikabs/hibernator/issues/134))
* job should be marked stale on terminal state ([#132](https://github.com/ardikabs/hibernator/issues/132))
* ensure correct data format passed for execution state ([#130](https://github.com/ardikabs/hibernator/issues/130))
* [exec/ec2] ensure restore point captures all instances regardless of state ([#123](https://github.com/ardikabs/hibernator/issues/123))
* inconsistent state handling ([#122](https://github.com/ardikabs/hibernator/issues/122))
* provide clear information on logs command ([#119](https://github.com/ardikabs/hibernator/issues/119))
* EC2 executor tolerate on missing instance ([#118](https://github.com/ardikabs/hibernator/issues/118))
* race condition between execution progress and completed event ([#117](https://github.com/ardikabs/hibernator/issues/117))
* internal cmd error handler ([#110](https://github.com/ardikabs/hibernator/issues/110))
* adjust notification lifecycle ([#106](https://github.com/ardikabs/hibernator/issues/106))
* execution summary also record on error phase ([#103](https://github.com/ardikabs/hibernator/issues/103))
* fix and refactor planner especially DAG for reverse ([#95](https://github.com/ardikabs/hibernator/issues/95))

### 🛠️ Code Refactoring

* restore manager single initialization ([#136](https://github.com/ardikabs/hibernator/issues/136))
* executor ec2 on wakeup flow to be idempotent ([#120](https://github.com/ardikabs/hibernator/issues/120))
* outcome messaging with domain-friendly message that include fix to consider stale resource during restore ([#116](https://github.com/ardikabs/hibernator/issues/116))
* slack auto layout ([#113](https://github.com/ardikabs/hibernator/issues/113))
* refine execution message on running and failure recovery ([#105](https://github.com/ardikabs/hibernator/issues/105))

### 🧹 Miscellaneous

* remove logger from timerset (notify) activity ([#153](https://github.com/ardikabs/hibernator/issues/153))
* adjust log format on ratelimiter ([#147](https://github.com/ardikabs/hibernator/issues/147))
* minor correctness ([#125](https://github.com/ardikabs/hibernator/issues/125))
* cosmetic change like adding TODO marker ([#109](https://github.com/ardikabs/hibernator/issues/109))

## [v1.5.0](https://github.com/ardikabs/hibernator/compare/v1.4.1...v1.5.0) (2026-03-27)

### ✨ Features

* removing old controller as well as --legacy-controller flag ([#82](https://github.com/ardikabs/hibernator/issues/82))
* new subcommand for override and restart action ([#79](https://github.com/ardikabs/hibernator/issues/79))
* introduce override state handling ([#78](https://github.com/ardikabs/hibernator/issues/78))
* **runner:** guarantee restore point on no-op shutdown + pipeline tests ([#76](https://github.com/ardikabs/hibernator/issues/76))

### 🐛 Bug Fixes

* the IN attribute in preview should be relative to user time ([#81](https://github.com/ardikabs/hibernator/issues/81))
* **executor:** empty restore point is considered no-op ([#75](https://github.com/ardikabs/hibernator/issues/75))
* **executor:** ignore notfound error on List API ([#70](https://github.com/ardikabs/hibernator/issues/70))
* **scheduler:** advance next event times past exception window boundaries ([#87](https://github.com/ardikabs/hibernator/issues/87))

### 🛠️ Code Refactoring

* DAG execution with depedency check ([#86](https://github.com/ardikabs/hibernator/issues/86))
* enhance provider reconciler  ([#83](https://github.com/ardikabs/hibernator/issues/83))
* **scheduler:** add support for multi schedule exception ([#85](https://github.com/ardikabs/hibernator/issues/85))

### 🧹 Miscellaneous

* rename internal patch to a clearer name and avoid using Error logs for handler terminal ([#80](https://github.com/ardikabs/hibernator/issues/80))
* refine recovery log ([#69](https://github.com/ardikabs/hibernator/issues/69))

## [v1.4.1](https://github.com/ardikabs/hibernator/compare/v1.4.0...v1.4.1) (2026-03-09)

### 🐛 Bug Fixes

* **executor:** ignore notfound error on List API ([#70](https://github.com/ardikabs/hibernator/issues/70))


## [v1.4.0](https://github.com/ardikabs/hibernator/compare/v1.3.2...v1.4.0) (2026-03-09)

### ✨ Features

* **controller:** Async Phase-Driven Reconciler ([#60](https://github.com/ardikabs/hibernator/issues/60))

### 🐛 Bug Fixes

* schedule evaluation off the evaluation for suspend exception ([#61](https://github.com/ardikabs/hibernator/issues/61))
* **cmd:** list and preview subcommand should consider exception ([#62](https://github.com/ardikabs/hibernator/issues/62))

### 🧹 Miscellaneous

* **controller:** remove unused metrics and better labeling ([#66](https://github.com/ardikabs/hibernator/issues/66))
* **controller:** integrate metrics to the controller ([#65](https://github.com/ardikabs/hibernator/issues/65))

## [v1.3.2](https://github.com/ardikabs/hibernator/compare/v1.3.1...v1.3.2) (2026-03-09)

### 🐛 Bug Fixes

* **executor:** ignore notfound error on List API ([#70](https://github.com/ardikabs/hibernator/issues/70))


## [v1.3.1](https://github.com/ardikabs/hibernator/compare/v1.3.0...v1.3.1) (2026-03-09)

### 🐛 Bug Fixes

* schedule evaluation off the evaluation for suspend exception ([#61](https://github.com/ardikabs/hibernator/issues/61))
* **cmd:** list and preview subcommand should consider exception ([#62](https://github.com/ardikabs/hibernator/issues/62))


## [v1.3.0](https://github.com/ardikabs/hibernator/compare/v1.2.1...v1.3.0) (2026-02-27)

### ✨ Features

* **cmd:** kubectl-hibernator more subcommand ([#51](https://github.com/ardikabs/hibernator/issues/51))

### 🐛 Bug Fixes

* recovery attempt handling and status updater with exclusion support ([#58](https://github.com/ardikabs/hibernator/issues/58))
* **executor:** handle notfound and alreadyexists error ([#54](https://github.com/ardikabs/hibernator/issues/54))

### 🛠️ Code Refactoring

* move validationwebhook to internal ([#57](https://github.com/ardikabs/hibernator/issues/57))


## [v1.2.1](https://github.com/ardikabs/hibernator/compare/v1.2.0...v1.2.1) (2026-02-26)

### 🐛 Bug Fixes

* **executor:** handle notfound and alreadyexists error ([#54](https://github.com/ardikabs/hibernator/issues/54))


## [v1.2.0](https://github.com/ardikabs/hibernator/compare/v1.1.3...v1.2.0) (2026-02-25)

### ✨ Features

* **cmd:** kubectl-hibernator prototyping ([#47](https://github.com/ardikabs/hibernator/issues/47))

### 🐛 Bug Fixes

* **internal:** handling RDS operation start and stop ([#43](https://github.com/ardikabs/hibernator/issues/43))
* **schedule:** add validation for same window ([#35](https://github.com/ardikabs/hibernator/issues/35))
* **scheduler:** proper schedule boundary handling ([#44](https://github.com/ardikabs/hibernator/issues/44))
* **webhook:** 1-minute wakeup warn on validation webhook ([#46](https://github.com/ardikabs/hibernator/issues/46))

### 🧹 Miscellaneous

* pipe all output to stderr for sync-version

## [v1.1.3](https://github.com/ardikabs/hibernator/compare/v1.1.2...v1.1.3) (2026-02-20)

### 🐛 Bug Fixes

* **webhook:** 1-minute wakeup warn on validation webhook ([#46](https://github.com/ardikabs/hibernator/issues/46))


## [v1.1.2](https://github.com/ardikabs/hibernator/compare/v1.1.1...v1.1.2) (2026-02-20)

### 🐛 Bug Fixes

* **internal:** handling RDS operation start and stop ([#43](https://github.com/ardikabs/hibernator/issues/43))
* **scheduler:** proper schedule boundary handling ([#44](https://github.com/ardikabs/hibernator/issues/44))

### 🧹 Miscellaneous

* pipe all output to stderr for sync-version

## [v1.1.1](https://github.com/ardikabs/hibernator/compare/v1.1.0...v1.1.1) (2026-02-14)

### 🐛 Bug Fixes

* **schedule:** add validation for same window ([#35](https://github.com/ardikabs/hibernator/issues/35)) ([#36](https://github.com/ardikabs/hibernator/issues/36))


## [v1.1.0](https://github.com/ardikabs/hibernator/compare/v1.0.0...v1.1.0) (2026-02-13)

### ✨ Features

* **api:** new semantic for ExecutionOperationSummary status
* **scheduler:** add default schedule buffer to 1-minute
* **scheduler:** support use case for full-day operation


### 🧹 Miscellaneous

* using make test instead of test-unit
* fail-fast on failing unit test
* bump README.md (for release)

## v1.0.0 (2026-02-12)

### ✨ Features

* readiness check for controller, streaming, and scheduler
* support multi-platform build
* fixed runner SA and EKS token signing
* complete the failing scenario, including the restore management
* initial helm chart release
* runner and tests ([#1](https://github.com/ardikabs/hibernator/issues/1))
* **controller:** improve schedule exception lifecycle and deterministic selection
* **executor:** enrich RDS Parameters to support more usecases
* **executor:** add logger parameter to executors for streaming operations
* **executor:** introduce waitConfig semantic for wait on complete scene
* **executor:** instead of concrete, change to interface based client
* **restore:** implement quality-aware data preservation with IsLive tracking
* **schedule:** implement ScheduleException CRD (RFC-0003)
* **streaming:** implement DualWriteSink with async log streaming and immediate-send streaming clients

### 🐛 Bug Fixes

* use target reference on handle error recovery phase reset
* reconciler infinite loop due to redundant watch from scheduleexception controller
* streaming client didnt stop gracefully during network failure
* workloadselector now adopt kubernetes LabelSelector
* **schedule:** fix schedule to not shift the next day, also add time/tzdata for time zone awareness

### 🛠️ Code Refactoring

* set architectural decision about error handling
* error handling between control plane and data plane (runner)
* await process, rename ID to Id for aws related executor
* refine e2e, replace with more clarity
* decided with simple target naming convention
* most likely refactor the pattern and refine E2E
* **api:** rename waitConfig to awaitCompletion for clearer intention
* **streaming:** decouple RestoreManager from controller
* **streaming:** emit logs with execution context and cache metadata

### 🧹 Miscellaneous

* core readiness check
* default value for image
* bump actions version
* fix lint
* add docker build for specific component
* move controller package to each context, add more unit test coverage
* bump dependencies
* Major project reorganization, documentation, and implementation updates
