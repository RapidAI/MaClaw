package browser

// checkoutCommitClickGuardJS installs a runtime commit-control guard in the
// page before any model script runs. Static analysis cannot prove which
// element a Turing-complete script will activate (aliases, positions, class
// names), so enforcement lives at the activation point itself: clicking a
// control whose own label is the order-submit/pay commit throws, no matter
// how the script found the element. Ordinary form controls — invoice,
// delivery time, address, coupons — pass through untouched, which is what
// keeps page scripts useful to the model on the order-review page.
//
// window.__maclawCommitAllow is the one element the deterministic ShopSubmit
// scan marked after the person's permit was consumed; everything else stays
// guarded. A determined script could still dispatch synthetic events or use a
// fresh iframe's pristine prototypes; that is deliberate-circumvention
// territory, not the model-error class this guard exists for.
const checkoutCommitClickGuardJS = `(function(){
  if (window.__maclawCommitGuardV1) return;
  window.__maclawCommitGuardV1 = true;
  var commitRe = /提交订单|确认订单并支付|立即支付|立即付款|去支付|去付款|确认支付|place (your )?order|pay now|submit order/i;
  var msg = 'checkout commit blocked: 提交订单/支付控件不能用页面脚本激活。请用单独的 click/press 动作或 shop_submit，由本人确认后执行。';
  var normT = function(s){ return String(s || '').replace(/\s+/g, ' ').trim(); };
  var labelOf = function(el){
    if (!el) return '';
    return normT(el.innerText || el.textContent || el.value || (el.getAttribute && (el.getAttribute('aria-label') || el.getAttribute('title') || el.getAttribute('name') || el.getAttribute('placeholder'))) || '').slice(0, 60);
  };
  try {
    var origClick = HTMLElement.prototype.click;
    HTMLElement.prototype.click = function(){
      if (this !== window.__maclawCommitAllow && commitRe.test(labelOf(this))) {
        throw new Error(msg + ' (' + labelOf(this) + ')');
      }
      return origClick.call(this);
    };
  } catch (e) {}
  try {
    if (typeof HTMLFormElement !== 'undefined') {
      var commitForm = function(form){
        try {
          var btns = form.querySelectorAll ? form.querySelectorAll('button,input[type="submit"],[role="button"],a') : [];
          for (var i = 0; i < btns.length; i++) { if (commitRe.test(labelOf(btns[i]))) return true; }
        } catch (e) {}
        return /trade\.jd\.com\/shopping\/order\/|cashier|checkout/i.test(String(location.href || ''));
      };
      ['submit', 'requestSubmit'].forEach(function(name){
        var orig = HTMLFormElement.prototype[name];
        if (typeof orig !== 'function') return;
        HTMLFormElement.prototype[name] = function(){
          if (this !== window.__maclawCommitAllow && commitForm(this)) {
            throw new Error(msg + ' (form ' + name + ')');
          }
          return orig.apply(this, arguments);
        };
      });
    }
  } catch (e) {}
})();
`
