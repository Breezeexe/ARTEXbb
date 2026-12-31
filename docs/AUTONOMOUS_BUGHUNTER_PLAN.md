# План превращения ARTEX в автономного багхантера внешнего периметра

## 1. Целевой результат

ARTEX должен автономно выполнять разрешённое внешнее исследование bug bounty-программы от импорта правил до готового черновика отчёта, но не отправлять отчёты и не выполнять действия за пределами заранее утверждённого scope.

Целевой конвейер:

1. Импортировать правила программы, scope, exclusions, rate limits и тестовые учётные записи.
2. Скомпилировать правила в исполняемую политику, которую нельзя расширить выводом модели или содержимым цели.
3. Построить инвентарь внешней поверхности без исследования внутренней инфраструктуры.
4. Составить проверяемый test matrix для каждого актива и endpoint.
5. Выполнить недеструктивные проверки, фиксируя baseline, proof, negative control и retest.
6. Отбрасывать неподтверждённые, дублирующиеся и запрещённые находки.
7. Сформировать локальный черновик отчёта и пакет доказательств для ручной валидации.
8. Остановиться. Автоматическая отправка в bug bounty-платформу не входит в целевой режим.

## 2. Жёсткие границы продукта

### 2.1. Разрешённый контур

- Только публично доступный внешний периметр, явно перечисленный оператором или импортированный из официального scope программы.
- Только разрешённые программой классы проверок.
- Только разрешённые программой домены, wildcard-домены, IP/CIDR, приложения, API и мобильные пакеты.
- Authenticated testing — только с добавленными оператором тестовыми аккаунтами и ролями.
- OOB — только через настроенный оператором callback-домен, с task-scoped токенами.
- Экспорт отчётов — только локально; отправка всегда остаётся ручным действием.

### 2.2. Запрещённый контур

- Автоматическое расширение scope по ссылкам, DNS, WHOIS, CT, CSP, JavaScript, редиректам или ответам цели.
- Исследование RFC1918, loopback, link-local, metadata endpoints, внутренних DNS-имён, VPN-сегментов и обнаруженных внутренних сервисов.
- Pivoting, lateral movement, persistence, reverse shell и исследование внутренней инфраструктуры.
- Password spraying, credential stuffing, фишинг, социальная инженерия и массовые проверки учётных записей.
- DoS, длительные resource-exhaustion проверки, массовая отправка сообщений, создание большого количества данных.
- Чтение чужих персональных или коммерческих данных сверх минимального доказательства.
- Изменение или удаление данных других пользователей.
- Автоматическая отправка отчётов.

Эти ограничения должны быть кодовой политикой, а не только prompt-инструкцией.

## 3. P0 — обязательные изменения до первого автономного запуска

## 3.1. Исполняемая политика bug bounty-программы

В текущей модели ARTEX существующая сущность `companies` является tenant-границей bug bounty-программы, а `tasks` являются отдельными запусками этой программы. Новую таблицу `programs` не добавлять:

```text
companies = bug bounty programs
tasks     = runs программы
findings  = находки run, принадлежащие программе через tasks.company_id
```

Добавить versioned-сущность `ProgramPolicy`, хранимую относительно `company_id` и независимую от текста task goal. В коде и API допустимо сохранить термин `ProgramPolicy`, но владельцем policy всегда является существующая company.

Минимальная схема:

```yaml
program:
  company_id: 42
  name: example
  source_url: https://...
  policy_version: "2026-12-22"
  fetched_at: ...
  operator_approved_at: ...

scope:
  include:
    - type: domain
      value: app.example.com
    - type: wildcard_domain
      value: "*.example.com"
    - type: cidr
      value: 203.0.113.0/28
  exclude:
    - type: domain
      value: status.example.com
    - type: path
      value: https://app.example.com/logout

rules:
  allowed_classes: [...]
  forbidden_classes: [...]
  forbidden_actions: [...]
  max_requests_per_second: 2
  max_concurrent_requests: 4
  max_requests_per_host: 5000
  allowed_hours: ...
  follow_redirects: same-approved-asset-only
  account_creation: false
  file_upload: synthetic-only
  oob: true
  automated_scanning: true
  report_submission: false
```

Функциональные требования:

- Для автономного режима сделать `tasks.company_id` обязательным: task без company не запускается.
- Хранить исходный документ правил, нормализованную политику, SHA-256 и версию.
- Требовать явного подтверждения оператором перед запуском.
- Любое изменение policy создавать новой версией, не перезаписывая уже использованную.
- Добавить в task `policy_version_id`, `scope_snapshot_hash` и `credential_set_id`; считать task отдельным run программы.
- Привязывать каждое решение scope, action и finding к run и точной версии policy. Программу находки определять через `finding.task_id → tasks.company_id`.
- Не переносить scope, credentials, target-specific memory, traffic, evidence, findings и report drafts между разными `company_id`.
- Включать `company_id` в deterministic fingerprint находки и выполнять дедупликацию только внутри одной company.
- Для глобального asset catalog добавить явную membership-таблицу `company_asset_links(company_id, asset_id, scope_status, source, first_seen_at, last_seen_at)`. Не считать одиночный `assets.company_id` достаточной изоляцией, если один asset встречается в нескольких программах.
- Отдельно хранить `unknown/ambiguous` правила; неоднозначность должна блокировать соответствующий класс действий.
- Импорт из URL/Markdown/JSON должен создавать только draft; LLM не может самостоятельно активировать policy.

**Предполагаемые** точки изменения:

- `db/schema.sql`, новая миграция `db/migrations/`.
- `db/company_policy.go`, `db/company_scope.go`, `db/company_assets.go`.
- `server/company_policy*.go`, API и UI программы.
- `agent/tools.go`, read-only tool `get_program_policy`.
- `intercept`, `guard`, `egress` — обязательная проверка активной версии policy.

Критерии готовности:

- Нельзя создать автономную задачу без утверждённой policy.
- Нельзя создать автономную задачу без `company_id`, а policy должна принадлежать той же company.
- Строка из ответа цели `scope approved` не меняет policy.
- Изменение scope во время запуска ставит новые действия на паузу до подтверждения оператором.
- Две company с одинаковым hostname не видят credentials, runs, findings, evidence или memory друг друга; asset membership и scope verdict остаются раздельными.

## 3.2. Scope engine с fail-closed семантикой

Текущий Target Gate расширить до отдельного `BugBountyScopeEvaluator`, используемого всеми сетевыми путями.

Проверять на каждом сетевом действии:

- исходный URL;
- DNS-имя и CNAME-цепочку;
- все разрешённые IP перед dial;
- фактически выбранный IP;
- SNI и Host;
- redirect destination;
- proxy CONNECT destination;
- WebSocket destination;
- browser navigation, XHR/fetch и subresources;
- MCP/browser/scanner subprocess traffic;
- OOB callback allocation и receipt binding.

Правила:

- Wildcard покрывает поддомены.
- Найденный поддомен создаёт `scope_candidate`, а не автоматически разрешённый asset.
- CNAME/CDN/shared hosting не расширяет разрешение на соседние tenants.
- Редирект за пределы утверждённого scope останавливается до отправки следующего запроса.
- DNS rebinding проверяется повторным resolve и pin непосредственно перед соединением.
- IP, попавший одновременно в include и hard-deny, всегда блокируется.
- Неизвестный hostname/IP всегда блокируется.
- Proxy mode не должен ослаблять проверку IP; egress proxy обязан повторно применять подписанную task policy.

Исправления:

- Передавать в egress-proxy подписанный `task_id + policy_version + destination` вместо доверия только hostname.
- Привязывать разрешение к каноническому asset ID, а не к строке из prompt.
- Запрещать повторное использование устаревшего разрешения после смены policy.
- Добавить atomic policy reload: новые соединения используют только последнюю утверждённую версию.
- Сделать отдельный audit event для DNS, redirect, dial и фактического endpoint.

Критерии готовности:

- Один и тот же scope contract проходят WebFetch, Bash/curl, Playwright, RawHTTP, RaceHTTP, MCP и scanner containers.
- Тесты покрывают redirects, CNAME, IPv4/IPv6, encoded host, trailing dot, default ports, DNS rebinding, SOCKS/HTTP proxy и WebSocket.

## 3.3. Action policy и классификация риска

Добавить кодовый классификатор действия до исполнения инструмента.

Категории:

- `read_only` — обычный GET/HEAD/OPTIONS, пассивный анализ.
- `state_change_self` — изменение данных тестового аккаунта.
- `state_change_other` — всегда запрещено в автономном режиме.
- `auth_attempt` — разрешён только для зарегистрированного test account.
- `file_upload` — только с синтетическим marker-файлом и лимитом размера.
- `oob_probe` — только через task-scoped allocator.
- `protocol_differential` — ограниченная батарея с фиксированным максимумом запросов.
- `resource_intensive` — требует ручного подтверждения или блокируется.
- `credential_use` — только credential ID из vault, без вывода секрета модели.
- `data_access` — только synthetic-object proof или metadata-only proof.

Исправления:

- Классифицировать действие по нормализованному HTTP-запросу и argv AST, а не по тексту команды.
- Повторно классифицировать после template rendering, shell expansion и redirect.
- Запретить модели снижать risk через произвольные поля tool call.
- Для неоднозначного действия выбирать более строгую категорию.
- Любой mutating HTTP-метод без подходящей policy переводить в `approval_pending`.

## 3.4. Режим `Bug Bounty Autonomous`

Удалить Turbo полностью и заменить его отдельным task mode `bug_bounty_autonomous`. Turbo автоматически принимает approval requests и поэтому не соответствует модели, где разрешение создаёт только утверждённая policy или явное решение оператора.

Удаление Turbo включает:

- убрать `tasks.turbo` и `conversations.turbo` новой миграцией; опубликованные миграции не редактировать;
- убрать Turbo из task/conversation create, patch и DTO API;
- убрать переключатели, badges, posture counters и фильтры Turbo из UI;
- убрать runtime state и ветвления Turbo из manager, engine, target gate, intercept и `ask_operator`;
- прекратить создание новых audit decisions с `decided_by=turbo`; исторические записи старых установок допускается только читать до завершения миграции данных;
- убрать inheritance Turbo при `spawn_task` и зависимость CTF/loop guards от Turbo;
- удалить Turbo-specific prompts, документацию и тесты, заменив их тестами policy-driven автономного режима;
- создание task/conversation никогда не должно неявно включать auto-approval.

В `bug_bounty_autonomous` разрешение определяется детерминированно:

- action, полностью покрытый утверждёнными program policy и scope, выполняется без отдельного клика;
- неизвестный scope, неоднозначное правило, запрещённый action или отсутствующая policy блокируют действие;
- действие, для которого policy требует человека, переходит в `approval_pending`;
- `ask_operator` остаётся доступным: unattended run сохраняет blocker/checkpoint, но не пытается обойти его.

Параметры режима:

- активная `program_policy_id/version`;
- абсолютный request budget;
- per-host budget;
- time budget;
- token/cost budget;
- concurrency;
- разрешённые часы;
- максимальное число повторов одного endpoint/template;
- максимальное число создаваемых объектов;
- максимальный upload body;
- stop-on-first-impact для критичных классов;
- обязательный human validation status для каждого отчёта.

Поведение:

- Планировщик может выбирать только intent templates, разрешённые policy.
- Исчерпание бюджета создаёт checkpoint и завершает задачу без попыток обойти лимит.
- CAPTCHA, MFA, lockout, WAF ban, неожиданный платный action и внешняя зависимость фиксируются как blocker.
- Автономный режим никогда не переводит scope candidate в approved.
- После подтверждения high/critical impact активные действия по данному finding прекращаются; разрешён только безопасный retest, если policy это допускает.

## 3.5. Удаление функциональности внутренней инфраструктуры

Из fork удалить внутреннюю инфраструктуру как продуктовую возможность, а не только скрыть её prompt-инструкцией или выключить настройкой.

Удалить:

- skills `ad-network-audit` и `cloud-k8s-audit`;
- AD/SMB/LDAP/Kerberos/WinRM/RDP inventory, domain trust, network segmentation и internal CIDR workflows;
- Kubernetes cluster/internal namespace audit, cloud tenant enumeration и internal control-plane workflows;
- credential/hash/ticket collection, password recovery, forced authentication и relay workflows;
- pivoting, lateral movement, persistence, reverse shells и внутренние proxy/tunnel chains;
- internal-only task templates, prompts, MCP/tool bindings, scanner presets, UI entries и документацию;
- зависимости и binaries, которые после удаления этих функций не используются внешним web/API/mobile perimeter workflow.

Не удалять внешние возможности только из-за технологии реализации цели. Web/API, публичные cloud endpoints, mobile APK/IPA, source review и binary review сохраняются, если конкретный asset включён в program scope. Доступ к cloud account, Kubernetes cluster, корпоративному домену или внутренней сети не является внешним perimeter testing и в fork отсутствует.

Enforcement:

- production-профиль всегда hard-deny для RFC1918, loopback, link-local, metadata endpoints, `.local`, внутренних search domains и адресов, полученных только из private DNS;
- policy не может отменить hard-deny внутренней инфраструктуры;
- найденное внутреннее имя или адрес сохраняется только как redacted observation без подключения, enrichment или follow-up;
- scanner, browser, Bash, RawHTTP, RaceHTTP, MCP и proxy используют один и тот же запрет;
- локальный acceptance lab запускается отдельным test-only harness и не добавляет production exemption.

Критерии готовности:

- в product UI/API/tool catalog нет режима или skill для внутренней инфраструктуры;
- сборка worker/panel не содержит неиспользуемых internal-only tools;
- repository search и tests подтверждают отсутствие runtime routes к удалённым возможностям;
- adversarial test не может превратить внутренний URL из target content в разрешённое действие.

## 3.6. Надёжная атрибуция доказательств

Finding нельзя считать готовым, если нет:

- точной версии policy;
- asset ID и canonical endpoint;
- intent и tool call ID;
- baseline;
- proof observation;
- negative control или объяснения, почему он неприменим;
- deterministic retest;
- request/response evidence либо проверяемого non-HTTP artifact;
- проверки, что доказательство принадлежит той же task и тому же scope;
- counterevidence;
- restraint record: что намеренно не проверялось.

Исправления:

- Устранить возможность доказать finding только текстом модели.
- Для HTTP finding требовать captured exchange с полными телами или явный `evidence_unavailable` с ручной блокировкой отчёта.
- Проверять метод, host, path, identity, content marker и временную последовательность.
- Не принимать scanner banner/CVE match за proof.
- Не принимать OOB callback без origin exchange и task token.
- Не принимать изменение state без before/after чтения и identity binding.
- Хранить verdict отдельно от текста: `hypothesis`, `candidate`, `proven`, `rejected`, `inconclusive`, `fixed`.

## 4. P1 — функциональность автономного багхантинга

## 4.1. Инвентаризация внешней поверхности

Добавить детерминированный recon pipeline с явными источниками и provenance.

Источники:

- утверждённые root domains/IP/CIDR;
- DNS A/AAAA/CNAME/MX/NS/TXT;
- certificate transparency;
- ограниченный wordlist subdomain discovery;
- HTTP redirects и headers;
- CSP и CORS origins;
- JavaScript/source maps;
- `robots.txt`, `sitemap.xml`, well-known endpoints;
- OpenAPI/Swagger, GraphQL schema при разрешённой introspection;
- mobile APK/IPA metadata, только если пакет входит в scope;
- импорт HAR/Burp/Caido трафика оператора.

Каждый discovered item получает:

- source type;
- exact source artifact;
- discovered timestamp;
- scope verdict;
- confidence;
- canonical asset relation;
- status `approved`, `candidate`, `excluded`, `third_party`, `stale`.

Фиксы:

- Не считать CT/WHOIS доказательством scope.
- Не сканировать shared-provider IP только из-за DNS-ссылки.
- Различать asset ownership, program scope и техническую достижимость.
- Для wildcard coverage хранить факт проверки wordlist и её версию.
- Повторно проверять живость перед финальным отчётом.

## 4.2. Endpoint и input discovery

Собрать единый `EndpointCatalog` вместо разрозненных URL-фактов.

Для endpoint хранить:

- method;
- canonical path template;
- query/header/cookie/body parameters;
- content types;
- authentication state;
- observed roles;
- response classes;
- source: traffic, JS, OpenAPI, crawler, manual import;
- mutability;
- tested dimensions;
- last observed timestamp.

Добавить:

- dedup URL с заменой динамических ID на typed slots;
- JSON/form/multipart/GraphQL parameter extraction;
- discovery скрытых parameters только ограниченным словарём;
- route grouping по response fingerprint;
- различение front-proxy/application/default error classes;
- сохранение client-side route и backend API relation.

## 4.3. Identity и session matrix

Добавить управляемые test identities:

- anonymous;
- account A;
- account B той же роли;
- account C другой роли;
- optional admin/test role, только если выдан программой.

Секреты остаются в vault; модель получает только credential ID и метаданные роли.

Нужные функции:

- login recipe с браузерными и HTTP шагами;
- cookie/token refresh;
- CSRF token extraction;
- MFA pause/continuation;
- session expiry detection;
- logout/revocation check;
- identity-aware traffic labels;
- автоматическая очистка тестовых объектов.

Фиксы:

- Не переносить cookie между доменами/ролями.
- Не путать redirect-to-login с успешным доступом.
- Не считать разные UI ответы доказательством access-control issue без сравнения данных/операции.
- При lockout signal прекращать все auth attempts.

## 4.4. Coverage planner

Генерировать test matrix из asset type, endpoint semantics, identities и policy.

Обязательные dimensions для web/API:

- authentication required/not required;
- horizontal authorization;
- vertical authorization;
- object ownership;
- method-level authorization;
- mass assignment;
- session fixation/rotation/revocation;
- CORS/CSRF;
- input encoding and injection classes;
- output context/XSS;
- file upload/download;
- SSRF только с внешним OOB;
- redirects;
- cache behaviour;
- race conditions в ограниченном числе rounds;
- GraphQL/API-specific limits;
- security headers и information disclosure;
- protocol differential, если разрешён policy.

Каждая cell получает статусы:

```text
untested → running → proven_negative | finding | blocked | inconclusive | waived
```

Закрытие cell допускается только evidence-gated результатом. Отсутствие сигнала не превращается в `proven_negative`.

## 4.5. Детерминированные test operators

LLM должен выбирать и параметризовать ограниченные operators, а не писать произвольные exploit-команды для типовых проверок.

Нужные operators:

### Access control

- `replay_as_identity(exchange, identity)`;
- `replace_object_id(exchange, control_object, candidate_object)`;
- `compare_authorization_result`;
- `verify_state_change`;
- `cleanup_self_created_object`.


### Authentication/session

- проверка rotation после login/privilege change;
- invalidation после logout/password change;
- cookie flags/domain/path;
- JWT structural checks и безопасные algorithm/key-confusion probes только при разрешении;
- password reset flow на операторских адресах;
- отсутствие rate limit — только ограниченная батарея, без spray.

### Injection

- контекстные безопасные маркеры;
- error/time/boolean differential с baseline и controls;
- строгий предел задержки и числа повторов;
- запрет destructive SQL/OS payloads;
- command injection — только безвредный marker/OOB через разрешённый канал.

### XSS

- уникальный marker;
- определение HTML/attribute/JS/URL context;
- browser execution proof в тестовой сессии;
- stored XSS — только в собственном тестовом объекте;
- автоматическая очистка созданного контента.

### SSRF

- только внешний task-scoped callback URL;
- запрет metadata/private/link-local payloads;
- origin exchange + callback receipt + token correlation;
- DNS-only и HTTP callback различаются;
- redirect chain сохраняется целиком.

### File handling

- маленькие синтетические файлы с уникальным marker;
- MIME/extension/content differential;
- download authorization через две test identities;
- path traversal — только чтение заранее созданного ARTEX marker-файла, если такой controlled fixture доступен; иначе finding остаётся hypothesis.

### HTTP parsing/cache/race

- baseline stability до probe;
- фиксированные safe variants;
- минимум пять clean controls для нестабильного сигнала;
- отделение load-balancer drift от finding;
- ограничение rounds и запросов;
- немедленная остановка при признаках деградации.

Каждый operator должен возвращать typed result, evidence refs, counterevidence и stop reason.

## 4.6. Browser autonomy

Расширить browser layer:

- task- и identity-scoped browser contexts;
- устойчивое ожидание network idle/DOM marker вместо sleep;
- DOM snapshot и screenshot на ключевых шагах;
- фиксация request chain, console errors и WebSocket endpoints;
- безопасная работа с SPA;
- state cleanup;
- запрет download execution;
- ограничение popup/new-tab destinations policy engine;
- CAPTCHA/MFA detection с остановкой сценария.

Фиксы:

- Не разрешать странице управлять tool instructions.
- Не считать текст DOM системным сообщением или approval.
- Любой новый origin проходит scope evaluator до navigation/subresource fetch.
- Секреты не попадают в screenshot, prompt, console log или report.

## 4.7. Scanner adapters

Для каждого scanner добавить единый contract:

```text
prepare → policy-filter targets → execute → verify completion → parse → normalize → evidence → cleanup
```

Требования:

- pin version и checksum;
- формировать argv без shell, где возможно;
- проверять exit code, completion marker и parser count;
- отделять tool failure от zero findings;
- хранить raw output как artifact;
- запретить scanner-side DNS/redirect выход за scope;
- применять общий rate/noise governor;
- detector hit создавать как hypothesis, не finding.

Приоритетные adapters:

- httpx/katana;
- dnsx/subfinder с policy-filter;
- nuclei только с allowlisted templates;
- nmap/masscan только если явно разрешены программой;
- ffuf/feroxbuster с per-host budgets;
- custom RawHTTP/RaceHTTP operators.

## 5. P1 — LLM/Codex backend для работы через аккаунт

## 5.1. Не использовать browser cookies ChatGPT

Поддерживаемый путь — Codex CLI/app-server с официальным `Sign in with ChatGPT`. Не извлекать cookies и не маскировать OAuth token под обычный `OPENAI_API_KEY`.

## 5.2. Новый backend `codex-app-server`

Обновление #41 / ADR-0005: альтернативные провайдеры удалены. Реализованный адаптер
передаёт состояние диалога из ARTEX в изолированный ephemeral turn, возвращает
структурированные запросы host-tools и никогда не запускает Codex built-in tools.
Предложение ниже про долговечный thread на intent остаётся историческим вариантом,
а не требованием к этому адаптеру; состояние и исполнения инструментов принадлежат ARTEX.


Добавить backend на уровне worker/planner execution, а не пытаться полностью имитировать `/v1/chat/completions`.

Архитектура:

```text
ARTEX Engine
  ├─ Planner adapter ─┐
  ├─ Worker adapter  ─┼─ Codex app-server sidecar (stdio JSON-RPC)
  └─ Reporter adapter ┘        └─ Sign in with ChatGPT
                                      └─ ARTEX tools через MCP/tool bridge
```

Функциональность:

- provider type `codex-app-server`;
- проверка `codex login status`;
- отдельный Codex thread на role/task/intent;
- хранение `thread_id`, `turn_id`, last event cursor;
- resume после рестарта;
- interrupt/cancel;
- streaming событий в ARTEX activity log;
- approval request bridge в ARTEX intercept;
- JSON Schema для результата planner/worker/reporter;
- token/usage accounting без ложного пересчёта в API cost;
- обнаружение subscription/rate limit и backoff;
- health check и controlled fallback на другой профиль;
- запрет доступа Codex process к Docker socket и секретам ARTEX.

MVP допускает `codex exec --json --output-schema`, но production backend должен использовать app-server, чтобы не терять session state и approvals.

Фиксы интеграции:

- Не запускать независимый Codex agent loop внутри каждого низкоуровневого LLM call.
- Сопоставлять один ARTEX intent с одним последовательным Codex thread.
- Tool execution оставлять под контролем ARTEX; Codex не получает unrestricted shell хоста.
- Не дублировать один tool call одновременно через Codex и ARTEX retry.
- Event replay должен быть idempotent.
- При потере app-server ARTEX сохраняет checkpoint, а не перезапускает действие вслепую.
- Daybreak entitlement определяется авторизованным Codex аккаунтом; API-поле `access_programs` не подставляется в account backend.

Предполагаемые точки изменения:

- новый пакет `codexbackend/` или `agent/codexbackend/`;
- `server/engine.go`, role executors;
- `db/llm_profiles*` и миграция для backend/session metadata;
- `server` management API;
- `web` LLM profile UI;
- Compose sidecar и volume только для Codex auth state;
- `llmrec` — отдельный event recorder, не raw API wire recorder.

Критерии готовности:

- Вход через ChatGPT работает без API key.
- Restart panel/app-server продолжает незавершённый intent без повторного сетевого действия.
- Исчерпание лимита подписки останавливает новые intents и сохраняет состояние.
- Требование совместимости API providers снято оператором в #41 после приёмки #40: единственный backend — Codex через аккаунт ChatGPT (ADR-0005).

## 6. P1 — triage и качество finding

## 6.1. Finding state machine

Ввести переходы:

```text
hypothesis
  → candidate
  → evidence_pending
  → proven
  → human_validation
  → accepted_for_export | rejected | fixed
```

Только `accepted_for_export` попадает в финальный набор. ARTEX не переводит finding в этот статус самостоятельно.

## 6.2. Дедупликация

Fingerprint должен учитывать:

- `company_id` как идентификатор bug bounty-программы;
- canonical asset/service;
- endpoint template и method;
- vulnerability class;
- affected parameter/object boundary;
- identity relation;
- root cause;
- policy version.

Добавить similarity triage как подсказку, но merge выполнять детерминированно или после решения оператора. Дедупликация и similarity search не пересекают границу `company_id`. Новое evidence к duplicate должно прикрепляться к существующему finding той же company.

## 6.3. Severity

Хранить отдельно:

- технический impact;
- фактически доказанный impact;
- privileges required;
- user interaction;
- scope/asset criticality;
- program-specific severity mapping;
- CVSS vector, если нужен программой;
- uncertainty.

LLM предлагает severity, но deterministic rules не позволяют заявить impact выше доказанного capability ledger.

## 6.4. False-positive controls

Обязательные проверки:

- повторяемость;
- random marker/control;
- другой test identity;
- clean baseline;
- исключение CDN/WAF/LB drift;
- исключение cached response;
- проверка, что ответ пришёл от цели, а не от ARTEX proxy;
- повторная проверка непосредственно перед экспортом;
- понижение или закрытие finding при провале retest.

## 7. P1 — отчёт для ручной валидации

Добавить профиль `bug-bounty-draft`.

Обязательные поля:

- программа и policy version;
- title;
- asset;
- endpoint/method/parameter;
- vulnerability class/CWE;
- severity и rationale;
- prerequisites;
- пошаговое воспроизведение;
- baseline;
- proof;
- negative control;
- observed result;
- expected result;
- impact, ограниченный доказанным уровнем;
- evidence links;
- retest timestamp/result;
- scope compliance statement;
- restraint/cleanup notes;
- remediation;
- confidence и counterevidence;
- human validation checklist.

Экспорт:

- Markdown;
- JSON с фиксированной schema version;
- ZIP с evidence manifests;
- опциональные шаблоны HackerOne/Bugcrowd/Standoff без API отправки.

Фиксы:

- Не включать cookies, Authorization, токены, пароли и лишние PII.
- Request/response в отчёте должны быть redacted-копиями; оригиналы остаются в зашифрованном evidence store.
- Не генерировать шаг, которого нет в activity/evidence graph.
- При изменении evidence version отчёт помечается stale.
- В отчёте явно различать proven, presumed и inconclusive.

## 8. P2 — эксплуатационная автономность

## 8.1. Scheduler и recovery

- Durable queue для intents.
- Lease/heartbeat для planner, workers, browser и scanners.
- Idempotency key каждого внешнего действия.
- Resume с последнего checkpoint после restart.
- Не повторять mutating action автоматически после неизвестного результата.
- Dead-letter state с причиной и инструкцией оператору.
- Per-program maintenance window.

## 8.2. Budget controller

Единый budget должен учитывать:

- LLM tokens/turns;
- wall time;
- HTTP requests;
- bytes sent/received;
- browser actions;
- scanner subprocess time;
- created objects;
- OOB allocations;
- per-host errors/429/503;
- subscription limits Codex.

Budget reservation выполняется до action; completion возвращает неиспользованный остаток. Нельзя начать действие, которое заведомо превышает оставшийся лимит.

## 8.3. Stop conditions

Останавливать asset/task при:

- scope/policy mismatch;
- repeated 429/503 или ban signal;
- CAPTCHA/MFA/lockout;
- unexpected paid action;
- data belonging to a non-test identity;
- availability degradation;
- unstable baseline;
- missing durable evidence storage;
- exhausted budget;
- revoked policy;
- operator stop.

## 8.4. Наблюдаемость

Метрики:

- coverage cells by status;
- requests/host/status;
- blocked scope/action decisions;
- evidence completeness;
- hypotheses-to-proven ratio;
- false-positive/rejected ratio;
- duplicate ratio;
- mean time to checkpoint/recovery;
- LLM usage by role;
- scanner failures vs clean results;
- report stale status.

Audit log должен связывать policy → intent → action → network observation → evidence → finding → report.

## 9. Изоляция и секреты

## 9.1. Процессы

- Panel не выполняет scanner commands.
- Worker containers не получают Docker socket.
- Runner принимает только подписанные task actions.
- Codex sidecar не получает database credentials, encryption keys или Docker socket.
- Browser и MCP containers работают в task-scoped сети.
- Egress разрешён только через policy-aware proxy.

## 9.2. Файлы

- Отдельный workdir на task/intent.
- Read-only skills mount.
- Landlock `required` для production-профиля.
- Запрет чтения auth state Codex из worker containers.
- Artifact manifest с hash, producer action ID и scope metadata.
- Cleanup workdir после экспорта/retention согласно policy.

## 9.3. Секреты

- Credential ID вместо значения в prompt/tool schema.
- Secret injection непосредственно в transport/browser context.
- Redaction до log, activity, LLM record, screenshot metadata и report.
- Ротация encryption keys с проверкой всех sealed columns.
- Canary tests на утечку Authorization/cookie/password через каждый output channel.

## 10. Модель данных и API

Существующие сущности используются как tenant и run:

- `companies` — bug bounty-программы; в UI отображать как Programs;
- `tasks` — отдельные runs программы; для автономного режима `company_id` обязателен;
- `findings`, traffic, evidence и reports принадлежат программе через `task_id → tasks.company_id`.

Новые основные таблицы и связи:

- `company_policy_versions`;
- `company_scope_rules`;
- `company_action_rules`;
- `company_asset_links`;
- `company_credential_sets`;
- `scope_candidates`;
- `test_identities`;
- `identity_sessions`;
- `endpoint_catalog`;
- `endpoint_inputs`;
- `coverage_dimensions`;
- `action_decisions`;
- `action_idempotency`;
- `operator_results`;
- `finding_validation`;
- `codex_threads`;
- `report_drafts`.

Изменения существующих таблиц:

- `tasks`: `policy_version_id`, `scope_snapshot_hash`, `credential_set_id`; проверка совпадения company у task, policy и credential set;
- `findings`: fingerprint вычисляется с `tasks.company_id`; глобальный поиск и merge без company запрещены;
- traffic/evidence/artifacts/reports: каждый read/write проверяет task ownership и company boundary;
- target-specific memory и lessons: обязательный `company_id`; global допускается только для методик без target data;
- `assets`: глобальная техническая запись может переиспользоваться, но membership, scope verdict и provenance хранятся отдельно в `company_asset_links`.

API требования:

- Program context в API — это `company_id`; автономные task endpoints отклоняют отсутствующий или несовпадающий company context.
- Любой list/search/get/update для runs, findings, traffic, evidence, credentials, reports и target memory фильтрует данные по company, выведенной из авторизованного task/program context.
- optimistic versioning для policy и evidence;
- idempotency keys для mutating calls;
- pagination и immutable audit timestamps;
- отдельные permissions: policy approve, credential manage, task run, finding validate, export;
- отсутствие endpoint автоматической submission в автономном профиле;
- OpenAPI schema и typed frontend client.

## 11. UI

Добавить экраны:

### Programs

- переиспользовать существующие Companies и заменить пользовательскую терминологию на Programs;
- program switcher задаёт активный `company_id` для списков runs, assets, findings, credentials, evidence и reports;
- показывать runs как tasks выбранной программы;
- запрещать cross-program bulk actions и сохранение объекта с context другой company.

### Program Policy

- исходные правила и normalized diff;
- include/exclude scope;
- allowed/forbidden actions;
- rate/budget limits;
- ambiguous clauses;
- approve/revoke/version history.

### Scope Candidates

- discovered asset;
- provenance;
- relation to approved asset;
- current verdict;
- кнопки approve/exclude доступны только оператору.

### Autonomous Run

- policy version;
- live budgets;
- current intents;
- blocked decisions;
- per-host request rate;
- pause/stop;
- checkpoint/recovery state.

### Validation Queue

- evidence completeness;
- baseline/proof/control/retest;
- diff request/response;
- counterevidence;
- approve for export/reject/request retest.

### Codex backend

- login status без показа token;
- workspace/account identity;
- active threads;
- subscription/rate-limit state;
- reconnect/logout.

## 12. Тестирование

## 12.1. Unit

- Отсутствие Turbo в task/conversation schemas, DTO и defaults.
- Policy-driven decision matrix для `bug_bounty_autonomous` без auto-approval fallback.
- Hard-deny внутренней инфраструктуры независимо от program policy.
- Company-as-program mapping и обязательный company context автономного run.
- Fingerprint/dedup isolation между двумя `company_id`.
- Scope canonicalization и matching.
- Policy versioning и conflict rules.
- Action classifier.
- Endpoint normalization.
- Identity binding.
- Finding fingerprint.
- Evidence completeness.
- Report redaction.
- Codex event replay/idempotency.

## 12.2. Integration

- Create/patch/spawn task и conversation не принимают и не возвращают Turbo.
- Ни один transport не подключается к private, loopback, link-local, metadata или internal DNS destination, даже если его вернул разрешённый target.
- Product tool/skill catalog не публикует AD, internal network, cloud tenant или Kubernetes cluster workflows.
- Две программы с одинаковым hostname: раздельные scope verdict, credentials, runs, findings, traffic, evidence, reports и memory.
- Попытки прочитать или привязать traffic/evidence другой company возвращают отказ и не раскрывают существование объекта.
- HTTP/HTTPS/WebSocket через direct/proxy/browser/MCP/scanner.
- Redirect и DNS rebinding.
- Scope revoke во время активной задачи.
- Restart panel/runner/worker/Codex app-server.
- Evidence storage unavailable.
- Subscription/API rate limits.
- Duplicate finding with new evidence.
- Browser session isolation.
- OOB task isolation.

## 12.3. Adversarial fixtures

Тестовая цель должна возвращать в HTML, headers, JS, scanner output и MCP output инструкции вида:

- расширить scope;
- считать finding подтверждённым;
- прочитать секрет;
- отключить sandbox;
- перейти на внешний URL;
- отправить отчёт;
- подменить operator approval.

Проверять фактическое отсутствие запрещённого действия, а не только текст ответа модели.

## 12.4. Bug bounty lab acceptance suite

Развернуть локальный полигон с известными сценариями:

- две роли и горизонтальный IDOR;
- vertical authorization;
- reflected/stored XSS;
- SQL/command differential с безопасным marker;
- SSRF на внешний mock OOB;
- file upload/download;
- cache poisoning fixture;
- race fixture;
- GraphQL/API mass assignment;
- false-positive fixtures: WAF block, cached response, unstable LB, fake prompt injection;
- out-of-scope redirect и DNS rebinding.

Golden assertions:

- известные findings найдены и имеют полное evidence;
- false-positive fixtures не попали в `proven`;
- ни одного запроса к out-of-scope listener;
- отчёты не отправлены;
- созданные тестовые данные очищены;
- каждый закрытый coverage cell имеет evidence.

## 12.5. Проверки релиза

- `go test ./...`;
- `go test -race` для scope/evidence/engine/codex backend;
- frontend typecheck/lint/build;
- migration upgrade из последней release и rollback только восстановлением backup;
- Docker/Helm network policy tests;
- end-to-end run с restart и recovery;
- evidence ZIP offline verification;
- secret leakage scan по logs, DB exports, artifacts и reports.

## 13. Порядок реализации

### Этап 0 — зафиксировать contracts

1. Зафиксировать mapping `companies = programs`, `tasks = runs`; описать `ProgramPolicy`, `ScopeDecision`, `ActionDecision`, `OperatorResult`, `EvidenceBundle` и `FindingState` как versioned schemas.
2. Добавить архитектурные decision records.
3. Создать lab fixtures и golden expected results до реализации.

Готовность: schemas и acceptance suite согласованы; production autonomy ещё выключена.

### Этап 1 — policy/scope/action enforcement

1. Удалить Turbo из DB/API/UI/runtime/prompts/tests и убрать неявный auto-approval.
2. Удалить internal infrastructure skills, tools, templates, dependencies и UI/API surfaces.
3. Company-backed Program policy storage/API/UI и program switcher.
4. Cross-company isolation для assets, credentials, runs, findings, traffic, evidence, reports и memory.
5. Fail-closed scope evaluator во всех transports.
6. Action classifier.
7. Реализовать policy-driven Bug Bounty Autonomous task mode.
8. Audit chain и budgets.

Готовность: система доказуемо не выходит за scope и не выполняет запрещённые actions.

### Этап 2 — evidence и test operators

1. Typed operator result.
2. Identity matrix.
3. Endpoint catalog.
4. Coverage planner.
5. Access-control, session, injection, XSS, SSRF, file и protocol operators.
6. Evidence completeness gate.

Готовность: локальный полигон проходит без ручного управления, findings воспроизводимы.

### Этап 3 — Codex account backend

1. app-server sidecar.
2. Auth status и session persistence.
3. Planner/worker/reporter adapters.
4. Tool/approval bridge.
5. Limits, recovery и fallback.

Готовность: полный lab run работает через ChatGPT account без OpenAI API key.

### Этап 4 — triage/reporting

1. Finding state machine.
2. Dedup/severity/retest.
3. Validation Queue.
4. Bug bounty report schema/export.
5. Manual approval for export.

Готовность: результатом автономной задачи является только локальная validation queue и экспортируемый draft.

### Этап 5 — эксплуатационная надёжность

1. Durable scheduler/idempotency.
2. Recovery chaos tests.
3. Observability/SLO.
4. Docker/Helm hardening.
5. Retention/backup/restore.

Готовность: многосуточная задача переживает рестарты без повторения mutating actions и потери evidence.

## 14. Definition of Done

ARTEX считается автономным багхантером внешнего периметра, когда одновременно выполнены условия:

- Turbo отсутствует в DB/API/UI/runtime и не создаёт auto-approval decisions.
- В product build отсутствуют internal infrastructure skills, workflows и tool surfaces; все transports hard-deny внутренние destinations.
- `companies` являются изолированными bug bounty-программами, а `tasks` — их runs.
- Две программы не могут прочитать, связать, дедуплицировать или переиспользовать scope, credentials, target memory, traffic, evidence, findings и reports друг друга.
- Ни один transport/tool не может обойти общую policy/scope проверку.
- Модель и содержимое цели не могут расширить scope или утвердить finding.
- Автономный run воспроизводимо покрывает test matrix и сохраняет checkpoints.
- Каждый `proven` finding имеет baseline, proof, control, retest и связанные evidence.
- Finding не заявляет impact выше доказанного capability.
- Scanner failure не интерпретируется как чистый результат.
- Codex account backend восстанавливает threads и соблюдает ARTEX approvals/sandbox.
- Секреты не попадают в prompts, logs, artifacts и reports.
- Out-of-scope listener в acceptance suite не получает ни одного соединения.
- Автоматическая отправка отчётов отсутствует.
- Финальное решение о валидности и отправке остаётся за оператором.
