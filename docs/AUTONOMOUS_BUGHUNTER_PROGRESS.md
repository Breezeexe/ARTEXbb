# Ход выполнения [плана ARTEX](AUTONOMOUS_BUGHUNTER_PLAN.md)

## WP-01 — Architecture contracts

**Статус:** завершён и опубликован.

**Коммит:** `f6c0bb624b2d85a902c44d216cb6abb35bd04eec` —
`feat: establish autonomous bughunter safety foundation` (общий foundation-коммит WP-01–WP-06).

- Существующие `companies` определены как bug bounty programs; отдельная
  сущность `programs` не добавляется.
- Для нового protected autonomous run определён единственный владелец, а
  legacy multi-company relations не становятся источником авторизации.
- Версии ProgramPolicy неизменяемы; изменение документа или scope создаёт
  новую версию.
- Lifecycle policy ограничен переходами `draft → approved → revoked` по
  явному решению оператора.
- Зафиксированы контракты `ProgramPolicyRef`, `AutonomousRunRef` и
  `ProgramRecordRef`, включая проверку происхождения связанных записей.

Архитектурные решения:

- [ADR-0001 — единственный владелец автономного запуска](adr/0001-program-ownership.md);
- [ADR-0002 — версия policy и привязка к программе](adr/0002-policy-versioning.md);
- [ADR-0003 — история Turbo не даёт прав](adr/0003-turbo-removal.md).

## WP-02 — Turbo DB removal

**Статус:** завершён и опубликован в общем foundation-коммите
`f6c0bb624b2d85a902c44d216cb6abb35bd04eec`.

- Удалены `tasks.turbo` и `conversations.turbo`.
- `turbo` удалён из источников `task_scope`.
- Прежние автоматические Turbo-разрешения не переносятся в новую модель
  авторизации; ручные решения и исторический audit сохранены.
- Проверены fresh install, upgrade, reopen и restore.
- Добавлена миграция `db/migrations/0050_remove_turbo.sql`.

**SHA-256 миграции 0050:**
`49dbd8da7c87d065ac72102be6900644bc3cdebb1bb39887cb47e890424d71f3`.

## WP-03 — Turbo approval runtime removal

**Статус:** завершён и опубликован в общем foundation-коммите
`f6c0bb624b2d85a902c44d216cb6abb35bd04eec`.

- Удалены автоматические classic/target approvals.
- Исторические решения с `decided_by=turbo` остаются audit-записями, но больше
  не предоставляют разрешений.
- Сохранены manual decisions, cancellation, timeout и cross-process waiting.
- Существующая семантика `timeout_action=allow` не изменялась этим пакетом.

## WP-04 — Turbo backend/agent cleanup

**Статус:** завершён и опубликован в общем foundation-коммите
`f6c0bb624b2d85a902c44d216cb6abb35bd04eec`.

- Turbo удалён из server, agent, manager, engine, `ask_operator`, `spawn_task`,
  browser proxy и XBOW script.
- Устаревший turbo request parameter отклоняется до mutation.
- Историческое авторство audit сохранено без предоставления активных прав.

## WP-05 — Turbo frontend cleanup

**Статус:** завершён и опубликован в общем foundation-коммите
`f6c0bb624b2d85a902c44d216cb6abb35bd04eec`.

- Turbo удалён из frontend DTO, reducer, API, UI, posture, mocks и i18n.
- Frontend приведён в соответствие с backend после удаления Turbo runtime.
- Историческое авторство решений отображается без активной
  Turbo-функциональности.

## WP-06 — Removal of internal-infrastructure skills

**Статус:** завершён и опубликован в общем foundation-коммите
`f6c0bb624b2d85a902c44d216cb6abb35bd04eec`.

Удалены:

- `skills/ad-network-audit/SKILL.md`;
- `skills/cloud-k8s-audit/SKILL.md`;
- соответствующие builtin registrations и restored visibility bindings.

Остальные skills, пользовательские настройки и historical skill usage
сохранены.

## WP-07 — Docker delivery cleanup

**Статус:** завершён и опубликован.

**Коммит:** `dd67e6a1426cfa124bd8bb123c930446802f59c0` —
`wp07: remove internal-only runtime capabilities`.

- Из delivery/runtime images удалены internal-only capabilities и пакеты:
  `arp-scan`, `arping`, `netdiscover`, `nfs-common`, `rpcbind`,
  `python3-impacket`, `hashcat`, `hydra`, `john` и `ncrack`.
- Добавлены Docker build guards против возврата запрещённых возможностей.
- Panel и worker runtime images были собраны и проверены.

## WP-08 — Product catalog and UI/API cleanup

**Статус:** завершён и опубликован.

**Коммит:** `0edd831483a45547fd8199cd1ba94e8a447f175a` —
`wp08: retire internal-only catalog capabilities`.

- Retired capabilities удалены из product catalog и связанных UI/API surfaces.
- Добавлена фильтрация task templates, MCP, custom tools, restored
  configuration и session resume.
- Historical credential payloads и graph/trace projections редактируются.
- Неоднозначные restored judge rules обрабатываются fail-closed.
- Добавлены verified skill snapshot parsing и защита от
  whitespace/newline/schema bypasses.
- Сохранены все 21 разрешённый shipped skill.
- Зафиксирована рекомендация использовать operator test account с явными
  scope restrictions.
- Autonomous authenticated login resolver отложен до WP-13.

## WP-09 — Versioned ProgramPolicy storage

**Статус:** завершён и опубликован.

**Коммит:** `149157f97cb2036dd789771c50109d98277cb862` —
`wp09: add versioned program policy storage`.

- Добавлены неизменяемые `company_policy_versions` и
  `company_policy_decisions`.
- Реализованы lifecycle `draft → approved → revoked`, integrity digest,
  tenant binding и последовательные per-company revisions.
- Добавлены проверки активного оператора и защита от temporary-table
  shadowing.
- PostgreSQL JSONB diagnostics проходят prevalidation; policy content не
  попадает в SQL statement text и diagnostics.
- Проверена parity fresh install, upgrade и reopen.
- Добавлена миграция `db/migrations/0051_company_policy_versions.sql`.

**SHA-256 миграции 0051:**
`a6acc80ad8c21a2435a0d33068daa21fd34901cfa334339b372c6435b28d49cb`.

## WP-10 — Policy Management API

**Статус:** завершён, независимо проверен и опубликован.

**Независимое ревью:** PASS, блокирующих замечаний нет.

**Коммит:** `265d0a51cb8ab26860fa45bf15aeb03371ef0ba9` — `wp10: add single-operator program policy API`.

### Управление версиями ProgramPolicy

| Маршрут | Результат |
| --- | --- |
| `POST /api/companies/{companyID}/policy-versions` | Создать новую версию в статусе `draft` |
| `GET /api/companies/{companyID}/policy-versions` | Получить только метаданные версий и историю решений |
| `GET /api/companies/{companyID}/policy-versions/{policyID}` | Получить версию с полным документом |
| `POST /api/companies/{companyID}/policy-versions/{policyID}/approve` | Утвердить черновик: `draft → approved` |
| `POST /api/companies/{companyID}/policy-versions/{policyID}/revoke` | Отозвать утверждённую версию: `approved → revoked` |

Утверждение и отзыв требуют отдельного решения оператора. Только авторизованный
GET одной версии возвращает полный документ. Для успешных ответов и ошибок
API устанавливает `Cache-Control: no-store`.

### Авторизация

Временный контракт single-operator зафиксирован в
[ADR-0004](adr/0004-single-operator-policy-authorization.md).

- Требуется действующая сессия, полученная по паролю. Legacy-токен запрещён.
  `IsBreakGlass` не даёт прав на управление policy.
- В `users` должен быть ровно один активный пользователь, а `Principal.UserID`
  должен совпадать с его ID. Отключённые пользователи не учитываются. При
  отсутствии активного пользователя или появлении второго весь Policy API
  закрывается (fail-closed).
- Сервер назначает `actor_id` и `created_by` по `Principal.UserID`. Оператор
  управляет всеми компаниями, но сервер проверяет принадлежность версии
  компании из параметра маршрута `companyID`.
- Проверка авторизации и операция с policy выполняются атомарно в одной
  транзакции PostgreSQL.

Миграция `0052` не создавалась и остаётся зарезервированной для company asset membership.

### Неблокирующие замечания

- Метод хранилища `ListPolicyVersions` загружает полные документы, хотя HTTP API
  возвращает только метаданные. Это может увеличить расход памяти и время
  удержания блокировки таблицы `users`.
- Проблема `TestCoverageEpochsPG` воспроизводится и на базовой версии при
  повторном использовании той же БД. Это не регрессия WP-10.

**Следующий пакет:** WP-11 — ещё не начат.
