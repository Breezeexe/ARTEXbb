# Ход выполнения [плана ARTEX](AUTONOMOUS_BUGHUNTER_PLAN.md)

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
