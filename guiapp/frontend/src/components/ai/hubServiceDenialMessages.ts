// A Hub service denial is about the tenant's own Hub service quota, never
// about a provider brand: the route behind the Hub can be any upstream, and
// the builtin official route forwards to a pool that multiplexes third-party
// models. Naming a brand there was wrong as often as it was right.
//
// The legacy needles that name a brand stay in the table so an older server's
// text is still recognized, but they render the same brand-neutral sentence.
const HUB_SERVICE_PERIOD_LIMITED_EN = "Hub service quota is period-limited: current-period credits are exhausted. Please try again later.";
const HUB_SERVICE_PERIOD_LIMITED_ZH = "Hub 服务周期限流：当前周期额度已用尽。";
const HUB_SERVICE_PERIOD_LIMITED_ZH_HANT = "Hub 服務週期限流：目前週期額度已用盡。";
const HUB_SERVICE_CREDITS_EXHAUSTED_EN = "Hub service credits are exhausted. Redeem more credits or switch to another provider.";
const HUB_SERVICE_CREDITS_EXHAUSTED_ZH = "Hub 服务额度已用尽：请兑换额度或切换其他模型提供方。";
const HUB_SERVICE_CREDITS_EXHAUSTED_ZH_HANT = "Hub 服務額度已用盡：請兌換額度或切換其他模型提供方。";
const HUB_SERVICE_GRANT_QUEUED_EN = "Hub service authorization is not active yet. Please try again later.";
const HUB_SERVICE_GRANT_QUEUED_ZH = "Hub 服务授权尚未生效，请稍后再试。";
const HUB_SERVICE_GRANT_QUEUED_ZH_HANT = "Hub 服務授權尚未生效，請稍後再試。";
const HUB_SERVICE_GRANT_EXPIRED_EN = "Hub service authorization has expired. Redeem a new grant or switch to another provider.";
const HUB_SERVICE_GRANT_EXPIRED_ZH = "Hub 服务授权已过期：请兑换新的授权额度或切换其他模型提供方。";
const HUB_SERVICE_GRANT_EXPIRED_ZH_HANT = "Hub 服務授權已過期：請兌換新的授權額度或切換其他模型提供方。";
const HUB_SERVICE_CREDITS_REQUIRED_EN = "Hub service requires active credits. Redeem credits or switch to another provider.";
const HUB_SERVICE_CREDITS_REQUIRED_ZH = "Hub 服务需要有效额度：请兑换额度或切换其他模型提供方。";
const HUB_SERVICE_CREDITS_REQUIRED_ZH_HANT = "Hub 服務需要有效額度：請兌換額度或切換其他模型提供方。";
const HUB_SERVICE_UNAVAILABLE_EN = "Hub service is temporarily unavailable. Refresh Hub service status and try again.";
const HUB_SERVICE_UNAVAILABLE_ZH = "Hub 服务暂不可用：请刷新 Hub 服务状态后重试。";
const HUB_SERVICE_UNAVAILABLE_ZH_HANT = "Hub 服務暫不可用：請重新整理 Hub 服務狀態後重試。";

/** Backend denial sentences keyed by the Chinese needle they arrive with. */
export const HUB_SERVICE_DENIAL_MESSAGES: Array<[needle: string, en: string, zhHans: string, zhHant: string]> = [
    ["MaClaw 官方周期限流：当前周期额度已用尽", HUB_SERVICE_PERIOD_LIMITED_EN, HUB_SERVICE_PERIOD_LIMITED_ZH, HUB_SERVICE_PERIOD_LIMITED_ZH_HANT],
    ["Hub 服务周期限流：当前周期额度已用尽", HUB_SERVICE_PERIOD_LIMITED_EN, HUB_SERVICE_PERIOD_LIMITED_ZH, HUB_SERVICE_PERIOD_LIMITED_ZH_HANT],
    ["MaClaw 官方额度已用尽", HUB_SERVICE_CREDITS_EXHAUSTED_EN, HUB_SERVICE_CREDITS_EXHAUSTED_ZH, HUB_SERVICE_CREDITS_EXHAUSTED_ZH_HANT],
    ["Hub 服务额度已用尽", HUB_SERVICE_CREDITS_EXHAUSTED_EN, HUB_SERVICE_CREDITS_EXHAUSTED_ZH, HUB_SERVICE_CREDITS_EXHAUSTED_ZH_HANT],
    ["MaClaw 官方授权尚未生效", HUB_SERVICE_GRANT_QUEUED_EN, HUB_SERVICE_GRANT_QUEUED_ZH, HUB_SERVICE_GRANT_QUEUED_ZH_HANT],
    ["Hub 服务授权尚未生效", HUB_SERVICE_GRANT_QUEUED_EN, HUB_SERVICE_GRANT_QUEUED_ZH, HUB_SERVICE_GRANT_QUEUED_ZH_HANT],
    ["MaClaw 官方授权已过期", HUB_SERVICE_GRANT_EXPIRED_EN, HUB_SERVICE_GRANT_EXPIRED_ZH, HUB_SERVICE_GRANT_EXPIRED_ZH_HANT],
    ["Hub 服务授权已过期", HUB_SERVICE_GRANT_EXPIRED_EN, HUB_SERVICE_GRANT_EXPIRED_ZH, HUB_SERVICE_GRANT_EXPIRED_ZH_HANT],
    ["MaClaw 官方需要有效额度", HUB_SERVICE_CREDITS_REQUIRED_EN, HUB_SERVICE_CREDITS_REQUIRED_ZH, HUB_SERVICE_CREDITS_REQUIRED_ZH_HANT],
    ["Hub 服务需要有效额度", HUB_SERVICE_CREDITS_REQUIRED_EN, HUB_SERVICE_CREDITS_REQUIRED_ZH, HUB_SERVICE_CREDITS_REQUIRED_ZH_HANT],
    ["MaClaw 官方服务商暂不可用", HUB_SERVICE_UNAVAILABLE_EN, HUB_SERVICE_UNAVAILABLE_ZH, HUB_SERVICE_UNAVAILABLE_ZH_HANT],
    ["Hub 服务暂不可用", HUB_SERVICE_UNAVAILABLE_EN, HUB_SERVICE_UNAVAILABLE_ZH, HUB_SERVICE_UNAVAILABLE_ZH_HANT],
];
