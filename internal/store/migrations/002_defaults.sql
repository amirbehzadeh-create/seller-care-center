-- Default settings, calendar and lists. All are editable from the admin panel.

INSERT INTO settings (k, v) VALUES
  ('success_cooldown_days', '14'),
  ('unreachable_cooldown_days', '7'),
  ('max_attempts', '3'),
  ('planning_horizon_days', '10'),
  ('session_hours', '12'),
  ('recheck_cache_minutes', '10'),
  ('claim_minutes', '20'),
  ('last_maintenance_day', '');

-- 0 = Saturday ... 4 = Wednesday working; Thursday/Friday closed.
INSERT INTO capacity_template (weekday, working, capacity) VALUES
  (0, 1, 20), (1, 1, 20), (2, 1, 20), (3, 1, 20), (4, 1, 20), (5, 0, 0), (6, 0, 0);

INSERT INTO fail_reasons (code, label, close_case, retry_days, counts_attempt, active, sort) VALUES
  ('no_answer',          'پاسخ نداد',                 0, 1, 1, 1, 10),
  ('busy',               'مشغول بود',                 0, 1, 1, 1, 20),
  ('switched_off',       'خاموش / در دسترس نبود',     0, 1, 1, 1, 30),
  ('callback_requested', 'درخواست تماس در زمان دیگر', 0, 1, 0, 1, 40),
  ('wrong_number',       'شماره اشتباه',              1, 0, 1, 1, 50),
  ('refused',            'تمایل به صحبت نداشت',       1, 0, 1, 1, 60),
  ('other',              'سایر',                       0, 1, 1, 1, 90);

INSERT INTO outcome_tags (code, label, active, sort) VALUES
  ('charged',           'شارژ انجام داد',             1, 10),
  ('will_charge',       'قول شارژ داد',               1, 20),
  ('restarted',         'کمپین دوباره فعال شد',       1, 30),
  ('new_campaign',      'کمپین تازه می‌سازد',          1, 40),
  ('planned_drop',      'کاهش برنامه‌ریزی‌شده',        1, 50),
  ('payment_issue',     'مشکل پرداخت',                1, 60),
  ('performance_issue', 'نارضایتی از عملکرد',         1, 70),
  ('stock_issue',       'مشکل موجودی کالا',            1, 80),
  ('technical_issue',   'مشکل فنی پنل',               1, 90),
  ('other',             'سایر',                        1, 100);
