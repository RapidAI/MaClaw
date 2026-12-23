// SYS-06 domain module: login & session authentication.
(function (root) {
  "use strict";
  root.__mbotModules = root.__mbotModules || {};
  root.__mbotModules.auth = function (app) {
    var state = app.state;
    var $ = app.$;
    var api = app.api;
    var json = app.json;
    var dataJSON = app.dataJSON;
    var sessionExpired = app.sessionExpired;
    var pageFocused = app.pageFocused;
    var focusFirst = app.focusFirst;
    var restoreFocus = app.restoreFocus;
    var hiddenFor = app.hiddenFor;

  function showLogin(step) {
    state.step = step;
    state.loginBusy = false;
    document.documentElement.dataset.step = step;
    $("screen-contact").classList.toggle("hidden", step !== "contact");
    $("screen-code").classList.toggle("hidden", step !== "code");
    $("login-back").classList.toggle("hidden", step === "contact");
    $("login-error").textContent = "";
    $("login-next").disabled = false;
    if (state.resendTimer) {
      window.clearInterval(state.resendTimer);
      state.resendTimer = 0;
    }
    $("login-resend").disabled = false;
    $("login-resend").textContent = "重新发送验证码";
    // The lead line follows the step: the code screen names the contact the
    // code was sent to and how long it stays valid, so the person does not
    // have to guess why a later entry suddenly refuses.
    $("login-lead").textContent = step === "code" && state.contact
      ? "验证码已发送到 " + state.contact + (state.expiresMin > 0 ? "，" + state.expiresMin + " 分钟内有效。" : "。")
      : "输入邮箱或手机号登录。";
  }

  // The server refuses a resend inside the cooldown window (RATE_LIMITED).
  // Count it down on the button itself so the refusal never has to be read.
  function armResendCooldown() {
    if (state.resendTimer) {
      window.clearInterval(state.resendTimer);
      state.resendTimer = 0;
    }
    if (!(state.resendCooldownSecs > 0)) return;
    var button = $("login-resend");
    button.disabled = true;
    button.textContent = state.resendCooldownSecs + " 秒后可重新发送";
    state.resendTimer = window.setInterval(function () {
      state.resendCooldownSecs -= 1;
      if (state.resendCooldownSecs > 0) {
        button.textContent = state.resendCooldownSecs + " 秒后可重新发送";
        return;
      }
      window.clearInterval(state.resendTimer);
      state.resendTimer = 0;
      button.disabled = false;
      button.textContent = "重新发送验证码";
    }, 1000);
  }

  // ?tenant_id= from shared links — card_store and get-credits use the same
  // parameter. Parsed by hand so the page never depends on URLSearchParams
  // being in the realm. The pin is honored silently; nothing on the page
  // names a workspace.
  function mbotQueryParam(href, name) {
    var query = String(href || "").split("?")[1];
    if (!query) return "";
    var pairs = query.split("#")[0].split("&");
    for (var i = 0; i < pairs.length; i++) {
      var pair = pairs[i];
      var eq = pair.indexOf("=");
      if (eq < 0) continue;
      if (decodeURIComponent(pair.slice(0, eq)) !== name) continue;
      try { return decodeURIComponent(pair.slice(eq + 1).replace(/\+/g, " ")); } catch (err) { return pair.slice(eq + 1); }
    }
    return "";
  }

  function loginError(data) {
    var code = data && (data.code || data.error);
    var messages = {
      CONTACT_REQUIRED: "请填写邮箱或手机号",
      CODE_REQUIRED: "请填写验证码",
      TENANT_MISMATCH: "这个账号不属于这个链接指向的团队",
      TENANT_AMBIGUOUS: "这个邮箱或手机号对应多个账号，请联系管理员",
      EMAIL_ROUTED_TO_ANOTHER_HUB: "这个账号在另一台 Hub 上",
      ACCOUNT_NOT_FOUND: "没有这个账号",
      INVALID_VERIFY_CODE: "验证码不对",
      VERIFY_LOCKED: "验证码错太多次，请重新获取",
      RATE_LIMITED: "请稍后再获取验证码"
    };
    $("login-error").textContent = messages[code] || (data && data.message) || "没能登录";
  }


  var loginWatchdog = 0;
  // A request that never answers must not leave the button disabled: the
  // person would be stuck looking at a page that does nothing.
  function armLoginWatchdog() {
    window.clearTimeout(loginWatchdog);
    loginWatchdog = window.setTimeout(function () {
      if (!state.loginBusy) return;
      state.loginBusy = false;
      $("login-next").disabled = false;
      loginError({ message: "网络不通，请再试一次" });
    }, 20000);
  }
  function bindLogin(gen, advance) {
    return function (res) {
      state.loginBusy = false;
      $("login-next").disabled = false;
      if (gen !== state.loginGen) return;
      if (res.status >= 400 || !res.data || !res.data.ok) { loginError(res.data); return; }
      advance(res.data);
    };
  }
  function bindLoginFail(gen) {
    return function () {
      state.loginBusy = false;
      $("login-next").disabled = false;
      if (gen !== state.loginGen) return;
      loginError({ message: "网络不通" });
    };
  }

  function mbotSendCode(contact) {
    var payload = {};
    var path;
    if (state.kind === "email") {
      path = "/api/mbot/auth/email/send-code";
      payload.email = contact;
    } else {
      path = "/api/mbot/auth/phone/send-code";
      payload.phone_number = contact;
    }
    // Only a pinned link sends a workspace; everything else is the server's
    // job (local scans, then the HubCenter route plane).
    if (state.tenantExplicit && state.tenantId) payload.tenant_id = state.tenantId;
    var sendGen = ++state.loginGen;
    json(path, payload, "POST", { auth: true }).then(function (res) {
      state.loginBusy = false;
      $("login-next").disabled = false;
      if (sendGen !== state.loginGen) return;
      if (res.status >= 400 || !res.data || !res.data.ok) {
        loginError(res.data);
        return;
      }
      // The ack names the workspace the code was stored under; verify echoes it.
      if (res.data.tenant_id) {
        state.tenantId = res.data.tenant_id;
        state.tenantExplicit = false;
      }
      // The ack also carries the validity window and the resend cooldown, so
      // the code screen can show both instead of leaving the person to guess.
      state.expiresMin = typeof res.data.expires_min === "number" ? res.data.expires_min : 0;
      state.resendCooldownSecs = typeof res.data.resend_cooldown_seconds === "number" ? res.data.resend_cooldown_seconds : 0;
      showLogin("code");
      armResendCooldown();
    }).catch(bindLoginFail(sendGen));
  }

  $("login-card").addEventListener("submit", function (event) {
    event.preventDefault();
    if (state.loginBusy) return;
    if (state.step === "contact") {
      var contact = $("mbot-contact").value.trim();
      // The form is novalidate (the browser bubble fights the custom error
      // line), so every step checks its own field; an empty field used to
      // travel to the server and came back as "没有这个账号", which reads
      // like a wrong account rather than an empty one.
      if (!contact) { loginError({ code: "CONTACT_REQUIRED" }); return; }
      if (contact !== state.lastContact) {
        // A new contact starts over: a workspace pinned by a link for a
        // different identity does not follow it.
        state.tenantId = "";
        state.tenantExplicit = false;
      }
      state.lastContact = contact;
      state.contact = contact;
      state.kind = contact.indexOf("@") >= 0 ? "email" : "phone";
      $("login-error").textContent = "";
      state.loginBusy = true;
      $("login-next").disabled = true;
      armLoginWatchdog();
      mbotSendCode(contact);
      return;
    }
    var verifyCode = $("mbot-code").value.trim();
    if (!verifyCode) { loginError({ code: "CODE_REQUIRED" }); return; }
    var verifyPath = state.kind === "email" ? "/api/mbot/auth/email/verify" : "/api/mbot/auth/phone/verify";
    var verifyBody = { tenant_id: state.tenantId, verify_code: verifyCode };
    if (state.kind === "email") verifyBody.email = state.contact;
    else verifyBody.phone_number = state.contact;
    var verifyGen = ++state.loginGen;
    state.loginBusy = true;
    $("login-next").disabled = true;
    armLoginWatchdog();
    json(verifyPath, verifyBody, "POST", { auth: true }).then(bindLogin(verifyGen, app.enterApp)).catch(bindLoginFail(verifyGen));
  });
  $("login-back").addEventListener("click", function () {
    state.loginGen++;
    showLogin("contact");
  });
  // The code expires. Asking for a new one used to mean walking all the way
  // back to the first step and typing the address again.
  $("login-resend").addEventListener("click", function () {
    if (state.loginBusy) return;
    if (!state.contact) { loginError({ code: "CONTACT_REQUIRED" }); return; }
    state.loginBusy = true;
    $("login-next").disabled = true;
    armLoginWatchdog();
    mbotSendCode(state.contact);
  });


    app.showLogin = showLogin;
    app.loginError = loginError;
    app.mbotQueryParam = mbotQueryParam;
  };
})(typeof window !== "undefined" ? window : globalThis);
