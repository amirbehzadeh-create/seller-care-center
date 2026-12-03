# شروع کار در Claude Code

۱. پوشهٔ پروژه را جدا کنید (پیشنهاد: بیرون از والت Obsidian) و git را راه بیندازید:

```bash
cp -R "~/Desktop/Chat GPT/DK Project/human-touch-crm" ~/code/human-touch-crm
cd ~/code/human-touch-crm
git init && git add -A && git commit -m "Human Touch CRM: initial base"
claude
```

۲. اولین پیام به Claude Code (کپی کنید):

```
CLAUDE.md و docs/PRODUCT.md را بخوان. این پروژه در محیطی بدون MySQL ساخته شده و لایهٔ دیتابیس هنوز اجرا نشده.
۱) make tidy را اجرا کن و go.sum را commit کن.
۲) make up و بعد make test-integration را اجرا کن؛ هر خطای SQL یا رفتاری را با ریشه‌اش برایم توضیح بده و درست کن.
۳) make admin و make demo را اجرا کن، سه سناریوی نمونه را از پنل اجرا کن و مسیر کامل
   (لیست امروز ← پرونده ← بازبینی ← تماس ناموفق «دوباره امروز» ← تماس موفق ← cooldown) را تست کن.
هر تناقض با docs/PRODUCT.md یا هر باگ را اول به من واضح بگو، بعد درست کن.
```

۳. قدم‌های بعدی پیشنهادی (به ترتیب):
- وارد کردن کوئری‌های واقعی CALL-08، CALL-10 و CALL-03 در پنل ادمین، با بازنویسی پارامترها به `:list_day` و خروجی `phone`
- ایمیل روزانهٔ لیست
- خروجی xlsx
- تخصیص پرونده به کارشناس
- ورود با SSO
- استقرار روی سرور شرکت (README، بخش استقرار)
