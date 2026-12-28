# Issue tracker: GitHub

Задачи и спецификации храним в [GitHub Issues форка Breezeexe/ARTEXbb](https://github.com/Breezeexe/ARTEXbb/issues).
Для внешних действий нужна отдельная явная команда оператора. Инструкция скилла «опубликовать» сама по себе такого разрешения не даёт.

## Выбор репозитория

В командах `gh issue` и `gh label` всегда указывай `-R Breezeexe/ARTEXbb`, а в `gh api` — путь `repos/Breezeexe/ARTEXbb/...`.
Не публикуй в upstream. Перед первой записью в сессии выполни `gh repo view Breezeexe/ARTEXbb --json nameWithOwner,hasIssuesEnabled`.
Если имя не совпадает или Issues отключены, остановись и сообщи оператору.

## Работа с задачами

В примерах `<номер>` и другие параметры в угловых скобках нужно заменить фактическими значениями.

- Получить задачу: `gh issue view <номер> -R Breezeexe/ARTEXbb --json number,title,body,labels,comments`.
- Найти открытые задачи: `gh issue list -R Breezeexe/ARTEXbb --state open --json number,title,body,labels,comments`. Для отбора по метке добавь `--label <метка>`.
- Опубликовать задачу или спецификацию: `gh issue create -R Breezeexe/ARTEXbb --title "Заголовок" --body-file -`. Передай текст через стандартный ввод.
- Добавить комментарий: `gh issue comment <номер> -R Breezeexe/ARTEXbb --body "Текст"`.
- Сменить статус: `gh issue edit <номер> -R Breezeexe/ARTEXbb --remove-label <старая> --add-label <новая>`. Сверяйся с [таблицей меток](triage-labels.md) и сохраняй остальные метки.
- Закрыть задачу: сначала объясни решение отдельным комментарием, затем выполни `gh issue close <номер> -R Breezeexe/ARTEXbb`.

## Подзадачи и зависимости

- При создании подзадачи добавь `--parent <родитель>`. Для существующей задачи используй `gh issue edit <родитель> -R Breezeexe/ARTEXbb --add-sub-issue <подзадача>`.
- При создании зависимой задачи добавь `--blocked-by <номер>`. Для существующей — `gh issue edit <задача> -R Breezeexe/ARTEXbb --add-blocked-by <блокирующая>`.
- Число открытых блокирующих задач: `gh api repos/Breezeexe/ARTEXbb/issues/<номер> --jq '.issue_dependencies_summary.blocked_by'`. Только явный ноль означает отсутствие открытых блокировок.
- Если связи GitHub недоступны, укажи в начале описания `Part of #123` или `Blocked by: #123, #456`. Для таких связей проверь состояние каждой указанной задачи отдельно.

## Pull requests as a triage surface

**PRs as a request surface: no.**

Не включай внешние PR в очередь разбора задач.

## Wayfinding operations

Для `$wayfinder` карта — одна задача с меткой `wayfinder:map` и разделами Notes, Decisions so far и Fog.
Связывай с ней подзадачи по правилам выше. Типы подзадач: `wayfinder:research`, `wayfinder:prototype`, `wayfinder:grilling`, `wayfinder:task`. Эти метки не входят в пять стандартных меток triage.

Для выбора следующей задачи получи список через `gh api --paginate repos/Breezeexe/ARTEXbb/issues/<карта>/sub_issues` или используй список в описании карты. Выбери первую открытую задачу без исполнителя и открытых блокировок.
После разрешения оператора назначь исполнителя через `gh issue edit <номер> -R Breezeexe/ARTEXbb --add-assignee @me`. По завершении оставь ответ, закрой задачу и добавь краткое решение со ссылкой в Decisions so far.
