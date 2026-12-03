// Show failure fields only for failed calls, and the date picker only for "pick a day".
document.addEventListener("DOMContentLoaded", function () {
  var form = document.getElementById("callform");
  if (!form) return;
  var failed = form.querySelector(".when-failed");
  var pick = form.querySelector(".when-pick");
  var step = form.querySelector("#step");
  function sync() {
    var r = form.querySelector('input[name="result"]:checked');
    var isFailed = r && r.value === "failed";
    failed.hidden = !isFailed;
    pick.hidden = !(isFailed && step && step.value === "pick_date");
  }
  form.addEventListener("change", sync);
  sync();
  form.addEventListener("submit", function () {
    var btn = form.querySelector("button.primary");
    if (btn) { btn.disabled = true; btn.textContent = "در حال ثبت…"; }
  });
});
