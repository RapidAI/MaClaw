import { localizeText } from "../../i18n/langSelect";
import { extractDailySMSLimit } from "./onboardingRegistration";

/**
 * Best-effort readable text for Wails/JS thrown values (Error, string,
 * {message}). Wails v3 rejects Go binding errors with a `RuntimeError`
 * subclass of Error, so `error.message` already carries the bare Go text;
 * `String(error)` would only add the runtime's `RuntimeError:` prefix.
 */
export function onboardingErrorText(error: unknown): string {
	let text: string;
	if (error instanceof Error) {
		text = error.message || error.name || String(error);
	} else if (typeof error === "string") {
		text = error;
	} else if (error && typeof error === "object") {
		const message = (error as { message?: unknown }).message;
		if (typeof message === "string" && message.trim()) {
			text = message;
		} else {
			try {
				text = JSON.stringify(error);
			} catch {
				text = String(error);
			}
		}
	} else {
		text = String(error || "");
	}
	// A leading "RuntimeError:"/"Error:" on the string form is runtime noise,
	// never part of the hub's message. Same strip as hubServiceI18n.
	return text.replace(/^(?:RuntimeError|Error)\s*:\s*/i, "");
}

export type OnboardingErrorLocalizeOptions = {
	/** "(hub.host)" suffix used by the mail-delivery wording; empty by default. */
	hubLabel?: string;
};

type TranslatedCode = { match: RegExp; zh: string; en: string; zhHant: string };

// Hub registration/onboarding error codes (hub/internal/httpapi) plus the Go
// bindings' local validation strings (guiapp/remote_activation.go), rendered
// as "<CODE>: <detail>". Specific families first: the activation catch and
// both dialog helpers funnel every unmapped fallthrough through here, so the
// table must cover the codes an operator can actually trigger onboarding with.
const TRANSLATED_CODES: ReadonlyArray<TranslatedCode> = [
	{ match: /PHONE_ALREADY_REGISTERED/, zh: "该手机号已注册，请不要重复注册。", en: "This phone number is already registered.", zhHant: "該手機號已註冊，請不要重複註冊。" },
	{ match: /INVALID_PHONE_NUMBER|valid phone number is required/, zh: "请输入有效手机号", en: "Please enter a valid phone number", zhHant: "請輸入有效手機號" },
	{ match: /PHONE_REGISTRATION_DISABLED/, zh: "该租户已停用手机号注册，请改用邮箱注册或联系管理员。", en: "This tenant has disabled phone registration. Use email registration or contact an administrator.", zhHant: "該租戶已停用手機號註冊，請改用電子郵件註冊或聯絡管理員。" },
	{ match: /PHONE_BIND_FAILED/, zh: "手机号绑定失败，请稍后重试或联系管理员。", en: "Phone binding failed. Try again later or contact an administrator.", zhHant: "手機號綁定失敗，請稍後重試或聯絡管理員。" },
	{ match: /INVALID_PHONE_IDENTITY/, zh: "手机号身份无效，请重新输入。", en: "The phone identity is invalid. Please enter it again.", zhHant: "手機號身分無效，請重新輸入。" },
	{ match: /SMS_PROVIDER_NOT_CONFIGURED/, zh: "短信验证服务尚未配置，请联系管理员。", en: "SMS verification is not configured. Contact an administrator.", zhHant: "簡訊驗證服務尚未配置，請聯絡管理員。" },
	{ match: /SMS_(?:VERIFY_)?SEND_FAILED/, zh: "短信验证码发送失败，请稍后重试。", en: "Failed to send the SMS verification code. Please try again later.", zhHant: "簡訊驗證碼發送失敗，請稍後重試。" },
	{ match: /INVALID_SMS_VERIFY_CODE/, zh: "短信验证码不正确，请重新输入。", en: "The SMS verification code is incorrect. Please enter it again.", zhHant: "簡訊驗證碼不正確，請重新輸入。" },
	{ match: /INVALID_SMS_VERIFY_REQUEST/, zh: "短信验证码格式不正确，请检查位数。", en: "The SMS verification code format is invalid. Check the code length.", zhHant: "簡訊驗證碼格式不正確，請檢查位數。" },
	{ match: /INVALID_VERIFY_CODE/, zh: "验证码不正确或已过期，请重新输入", en: "The verification code is incorrect or expired.", zhHant: "驗證碼不正確或已過期，請重新輸入" },
	{ match: /VERIFY_CODE_REQUIRED/, zh: "请输入验证码", en: "Please enter the verification code.", zhHant: "請輸入驗證碼" },
	{ match: /VERIFY_LOCKED/, zh: "错误次数过多，请重新获取验证码", en: "Too many attempts. Request a new code.", zhHant: "錯誤次數過多，請重新獲取驗證碼" },
	{ match: /RATE_LIMITED/, zh: "验证码发送过于频繁，请稍后重试", en: "Please wait before requesting another code.", zhHant: "驗證碼發送過於頻繁，請稍後重試" },
	{ match: /REGISTRATION_METHOD_CHANGED_TO_PHONE/, zh: "注册路由已更新为仅支持手机号，请返回后使用手机号继续", en: "The registration route now accepts phone numbers only. Go back and use a phone number.", zhHant: "註冊路由已更新為僅支援手機號，請返回後使用手機號繼續" },
	{ match: /REGISTRATION_ROUTE_NOT_FOUND/, zh: "当前没有可用的注册路由，请稍后重试", en: "No registration route is currently available. Please try again shortly.", zhHant: "目前沒有可用的註冊路由，請稍後重試" },
	{ match: /EMAIL_ALREADY_REGISTERED/, zh: "该邮箱已注册，请不要重复注册。", en: "This email address is already registered.", zhHant: "該電子郵件已註冊，請不要重複註冊。" },
	{ match: /INVALID_IDENTITY_FORMAT|user id contains an unexpected prefix/i, zh: "用户ID格式不正确，请直接填写邮箱或手机号，不要带前缀", en: "The user ID format is not valid. Enter the email address or phone number directly, without a prefix.", zhHant: "使用者ID格式不正確，請直接填寫電子郵件或手機號，不要帶前綴" },
	{ match: /INVALID_EMAIL|valid email is required/, zh: "请输入有效的邮箱地址", en: "Please enter a valid email address.", zhHant: "請輸入有效的電子郵件地址" },
	{ match: /EMAIL_DOMAIN_NOT_ALLOWED/, zh: "该邮箱域名未被允许注册，请联系管理员或改用允许的邮箱域名。", en: "This email domain is not allowed for registration. Contact an administrator or use an allowed email domain.", zhHant: "該電子郵件網域未被允許註冊，請聯絡管理員或改用允許的電子郵件網域。" },
	{ match: /EMAIL_REGISTRATION_DISABLED/, zh: "该租户已停用邮箱注册，请改用手机号注册或联系管理员。", en: "This tenant has disabled email registration. Use phone registration or contact an administrator.", zhHant: "該租戶已停用電子郵件註冊，請改用手機號註冊或聯絡管理員。" },
	{ match: /EMAIL_BLOCKED/, zh: "该邮箱已被限制注册，请联系管理员。", en: "This email address is blocked from registration. Contact an administrator.", zhHant: "該電子郵件已被限制註冊，請聯絡管理員。" },
	{ match: /EMAIL_VERIFICATION_REQUIRED/, zh: "该租户要求先验证邮箱，请先获取验证码。", en: "This tenant requires email verification first. Request a verification code.", zhHant: "該租戶要求先驗證電子郵件，請先獲取驗證碼。" },
	{ match: /EMAIL_ROUTED_TO_ANOTHER_HUB/, zh: "该邮箱已绑定到其他 Hub，请检查输入的 Hub 地址或邀请码。", en: "This email is bound to a different Hub. Check the Hub address or invitation code you entered.", zhHant: "該電子郵件已綁定到其他 Hub，請檢查輸入的 Hub 位址或邀請碼。" },
	{ match: /INVALID_INVITATION_CODE|INVITATION_CODE_NOT_ROUTED/, zh: "邀请码无效或无法找到对应 Hub", en: "The invitation code is invalid or cannot be routed to a Hub.", zhHant: "邀請碼無效或無法找到對應 Hub" },
	{ match: /MACHINE_UNAUTHORIZED/, zh: "Hub 拒绝了该设备的请求：设备凭据缺失或已过期。请重新连接 Hub 后重试。", en: "The Hub rejected this device request: machine credentials are missing or expired. Reconnect the Hub and try again.", zhHant: "Hub 拒絕了該裝置的請求：裝置憑證缺失或已過期。請重新連線 Hub 後重試。" },
	{ match: /TENANT_MISMATCH/, zh: "当前账号与该 Hub 租户不匹配，请确认输入的信息或联系管理员。", en: "This account does not belong to that Hub tenant. Confirm the details or contact an administrator.", zhHant: "目前帳號與該 Hub 租戶不匹配，請確認輸入的資訊或聯絡管理員。" },
	{ match: /REGISTRATION_DISABLED/, zh: "该租户当前不接受新注册，请联系管理员。", en: "This tenant is not accepting new registrations. Contact an administrator.", zhHant: "該租戶目前不接受新註冊，請聯絡管理員。" },
	{ match: /CONTACT_REQUIRED/, zh: "请输入邮箱或手机号", en: "Please enter an email address or phone number.", zhHant: "請輸入電子郵件或手機號" },
];

/**
 * Localize a hub/registration error for onboarding surfaces. Known codes map
 * to operator sentences; anything else passes through stripped of the
 * runtime's `RuntimeError:` prefix so the raw detail stays visible.
 */
export function localizeOnboardingRegistrationError(
	error: unknown,
	lang: string | undefined,
	options: OnboardingErrorLocalizeOptions = {},
): string {
	const message = onboardingErrorText(error);
	const t = (zh: string, en: string, zhHant: string = zh) => localizeText(lang, en, zh, zhHant);
	if (message.includes("SMS_DAILY_LIMIT_REACHED")) {
		const limit = extractDailySMSLimit(message);
		return limit
			? t(`今日短信验证码次数已达上限（每天最多 ${limit} 次），请明天再试或联系管理员。`, `Daily SMS verification limit reached (max ${limit} per day). Try again tomorrow or contact an administrator.`, `今日簡訊驗證碼次數已達上限（每天最多 ${limit} 次），請明天再試或聯絡管理員。`)
			: t("今日短信验证码次数已达上限，请明天再试或联系管理员。", "Daily SMS verification limit reached. Try again tomorrow or contact an administrator.", "今日簡訊驗證碼次數已達上限，請明天再試或聯絡管理員。");
	}
	if (message.includes("MAIL_NOT_CONFIGURED")) {
		return t(`该 Hub${options.hubLabel || ""} 尚未配置邮件服务，请联系管理员`, `This Hub${options.hubLabel || ""} has not configured email delivery. Contact an administrator.`, `該 Hub${options.hubLabel || ""} 尚未設定郵件服務，請聯絡管理員`);
	}
	if (message.includes("MAIL_SEND_FAILED")) {
		return t(`Hub${options.hubLabel || ""} 邮件服务器未能投递验证码。请让管理员检查 SMTP 日志或发送测试邮件`, `The Hub${options.hubLabel || ""} mail server could not deliver the code. Ask an administrator to check SMTP logs or send a test email.`, `Hub${options.hubLabel || ""} 郵件伺服器未能投遞驗證碼。請讓管理員檢查 SMTP 日誌或發送測試郵件`);
	}
	for (const entry of TRANSLATED_CODES) {
		if (entry.match.test(message)) return t(entry.zh, entry.en, entry.zhHant);
	}
	return message;
}
