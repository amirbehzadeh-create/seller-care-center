-- The first day a task was planned for. A replan may move a task to a later day before that day
-- passes; when the task is finally missed, its "original due time" (overdue_since) is this day.
ALTER TABLE call_tasks ADD COLUMN first_planned_date DATE NULL AFTER planned_date;
UPDATE call_tasks SET first_planned_date = COALESCE(overdue_since, planned_date) WHERE first_planned_date IS NULL;
