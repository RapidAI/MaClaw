import {
    CancelCodeGenSSOPolling,
    CancelCursorOAuth,
    CancelDevEcoOAuth,
    CancelGeminiUltraOAuth,
    CancelGitHubCopilotOAuth,
    CancelKimiCodeOAuth,
    CancelMiniMaxCodeOAuth,
    CancelLobsterAIOAuth,
    CancelOpenAIOAuth,
    CancelQoderOAuth,
    CancelTraeOAuth,
    CancelDevinLogin,
    CompleteDevinLoginWithToken,
    CancelWorkBuddyOAuth,
    CancelXAIOAuth,
    CancelZhipuCodingOAuth,
    CompleteAnthropicOAuth,
    StartAnthropicOAuth,
    StartCodeGenProviderSSOEmbedded,
    StartCursorOAuth,
    StartDevEcoOAuth,
    StartGeminiUltraOAuth,
    StartGitHubCopilotOAuth,
    StartKimiCodeOAuth,
    StartMiniMaxCodeOAuth,
    StartLobsterAIOAuth,
    StartOpenAIOAuth,
    StartQoderOAuth,
    StartTraeOAuth,
    StartDevinLogin,
    WaitDevinLogin,
    StartWorkBuddyOAuth,
    StartXAIOAuth,
    StartZhipuCodingOAuth,
    WaitCodeGenSSOResult,
    WaitCursorOAuth,
    WaitDevEcoOAuth,
    WaitGeminiUltraOAuth,
    WaitGitHubCopilotOAuth,
    WaitKimiCodeOAuth,
    WaitMiniMaxCodeOAuth,
    WaitLobsterAIOAuth,
    WaitQoderOAuth,
    WaitTraeOAuth,
    WaitZhipuCodingOAuth,
} from "../../../wailsjs/go/main/App";
import { copyKimiCodeUserCode } from "./LLMConfigOAuthFields";
import {
    isCursorProvider,
    isDevEcoProvider,
    isGeminiUltraProvider,
    isKimiCodeProvider,
    isMiniMaxCodeProvider,
    isLobsterAIProvider,
    isQoderProvider,
    isTraeProvider,
    isWorkBuddyProvider,
    isZhipuCodingProvider,
    LOBSTERAI_PROVIDER,
    QODER_CN_PROVIDER,
    QODER_GLOBAL_PROVIDER,
    TRAE_CN_PROVIDER,
    TRAE_GLOBAL_PROVIDER,
} from "./providerLogos";

type Translate = (en: string, zhHans: string, zhHant?: string) => string;

let devinPasteEpoch = 0;

/** Saves a token copied from the Devin login page or Provide auth token. */
export async function completeDevinPastedToken(token: string): Promise<string> {
    const value = token.trim();
    if (!value) throw new Error("请粘贴 Devin 授权令牌");
    const epoch = ++devinPasteEpoch;
    try {
        return await CompleteDevinLoginWithToken(value);
    } catch (err) {
        if (devinPasteEpoch === epoch) devinPasteEpoch = epoch - 1;
        throw err;
    }
}

/** Edition sent to StartQoderOAuth for the 国内/国际 pair. */
export function qoderEdition(providerName?: string): string | null {
    if (!isQoderProvider(providerName)) return null;
    return providerName === QODER_GLOBAL_PROVIDER ? "global" : "cn";
}

/** Edition sent to StartTraeOAuth for the 国内/国际 pair. */
export function traeEdition(providerName?: string): string | null {
    if (!isTraeProvider(providerName)) return null;
    return providerName === TRAE_GLOBAL_PROVIDER ? "global" : "cn";
}

export function cancelNamedProviderOAuth(providerName?: string) {
    if (providerName === "CodeGen") {
        void CancelCodeGenSSOPolling();
        return;
    }
    if (providerName === "GitHub Copilot") {
        CancelGitHubCopilotOAuth();
        return;
    }
    if (isCursorProvider(providerName)) {
        void CancelCursorOAuth();
        return;
    }
    if (isDevEcoProvider(providerName)) {
        void CancelDevEcoOAuth();
        return;
    }
    if (isGeminiUltraProvider(providerName)) {
        void CancelGeminiUltraOAuth();
        return;
    }
    if (providerName === "xAI-Grok") {
        void CancelXAIOAuth();
        return;
    }
    if (providerName === "Devin") {
        void CancelDevinLogin();
        return;
    }
    if (isWorkBuddyProvider(providerName)) {
        void CancelWorkBuddyOAuth();
        return;
    }
    if (isKimiCodeProvider(providerName)) {
        void CancelKimiCodeOAuth();
        return;
    }
    if (isMiniMaxCodeProvider(providerName)) {
        void CancelMiniMaxCodeOAuth();
        return;
    }
    if (isQoderProvider(providerName)) {
        void CancelQoderOAuth();
        return;
    }
    if (isTraeProvider(providerName)) {
        void CancelTraeOAuth();
        return;
    }
    if (isLobsterAIProvider(providerName)) {
        void CancelLobsterAIOAuth();
        return;
    }
    if (isZhipuCodingProvider(providerName)) {
        void CancelZhipuCodingOAuth();
        return;
    }
    CancelOpenAIOAuth();
}

export function cancelAllNativeOAuth() {
    CancelOpenAIOAuth();
    void CancelCursorOAuth();
    void CancelDevEcoOAuth();
    void CancelGeminiUltraOAuth();
    void CancelXAIOAuth();
    void CancelDevinLogin();
    void CancelWorkBuddyOAuth();
    void CancelKimiCodeOAuth();
    void CancelMiniMaxCodeOAuth();
    void CancelQoderOAuth();
    void CancelTraeOAuth();
    void CancelLobsterAIOAuth();
    void CancelZhipuCodingOAuth();
}

export function oauthBrowserHelp(name: string, t: Translate): string {
    if (name === "xAI-Grok") {
        return t("Click below to authorize with your xAI account in the browser. After you approve, MaClaw finishes automatically.", "点击下方按钮，将在浏览器中完成 xAI 账号授权。允许后这里会自动完成，不用复制验证码。");
    }
    if (name === "Devin") {
        return t("Uses the same account as the Devin IDE on this computer. You can also paste a Devin auth token.", "使用与本机 Devin IDE 相同的账号。也可以粘贴 Devin 的授权令牌。");
    }
    if (isWorkBuddyProvider(name)) {
        return t("Click below to authorize with your WorkBuddy account in the browser.", "点击下方按钮，将在浏览器中完成 WorkBuddy 账号授权。");
    }
    if (isCursorProvider(name)) {
        return t("Click below to authorize with your Cursor account in the browser. After you approve, MaClaw finishes automatically.", "点击下方按钮，将在浏览器中打开 Cursor 登录页。允许后这里会自动完成，不用复制验证码。");
    }
    if (isKimiCodeProvider(name)) {
        return t("Click below to authorize with your Kimi Code account in the browser.", "点击下方按钮，将在浏览器中完成 Kimi Code 账号授权。");
    }
    if (isMiniMaxCodeProvider(name)) {
        return t("Click below to authorize with your MiniMax Code account in the browser.", "点击下方按钮，将在浏览器中完成 MiniMax Code 账号授权。");
    }
    if (isQoderProvider(name)) {
        return t("Click below to authorize with your Qoder account in the browser. After you approve, MaClaw finishes automatically.", "点击下方按钮，将在浏览器中打开 Qoder 授权页。登录并允许后这里会自动完成，无需复制验证码。");
    }
    if (isTraeProvider(name)) {
        return t("Click below to authorize with your Trae account in the browser. After the redirect back, MaClaw finishes automatically.", "点击下方按钮，将在浏览器中打开 Trae 授权页。登录授权后页面会自动回跳，这里会完成登录，无需复制验证码。");
    }
    if (isLobsterAIProvider(name)) {
        return t("Click below to sign in to LobsterAI in the browser. After the redirect back, MaClaw finishes automatically.", "点击下方按钮，将在浏览器中打开 LobsterAI 登录页。登录后页面会自动回跳，这里会完成登录，无需复制验证码。");
    }
    if (isDevEcoProvider(name)) {
        return t("Click below to sign in with your HUAWEI ID in the browser. After the redirect back, MaClaw finishes automatically.", "点击下方按钮，将在浏览器中打开华为账号登录页。登录并授权 DevEco Code 后页面会自动回跳，这里会完成登录，无需复制验证码。");
    }
    if (isGeminiUltraProvider(name)) {
        return t("Click below to sign in with your Google account and authorize Gemini Ultra in the browser. The built-in OAuth client is used unless you enter a custom one.", "点击下方按钮，在浏览器中使用 Google 账号完成 Gemini Ultra 授权。默认使用内置 OAuth 客户端，无需填写 Client ID。");
    }
    return t("Click below to authorize with your OpenAI account in the browser.", "点击下方按钮，将在浏览器中完成 OpenAI 账号授权。");
}

export function oauthSignInLabel(name: string, t: Translate): string {
    if (name === "xAI-Grok") return t("Sign in with xAI", "使用 xAI 账号登录");
    if (name === "Devin") return t("Sign in with Devin", "使用 Devin 账号登录");
    if (isWorkBuddyProvider(name)) return t("Sign in with WorkBuddy", "使用 WorkBuddy 账号登录");
    if (isCursorProvider(name)) return t("Sign in with Cursor", "使用 Cursor 账号登录");
    if (isKimiCodeProvider(name)) return t("Sign in with Kimi Code", "使用 Kimi Code 账号登录");
    if (isMiniMaxCodeProvider(name)) return t("Sign in with MiniMax Code", "使用 MiniMax Code 账号登录");
    if (isQoderProvider(name)) return t("Sign in with Qoder", "使用 Qoder 账号登录");
    if (isTraeProvider(name)) return t("Sign in with Trae", "使用 Trae 账号登录");
    if (isLobsterAIProvider(name)) return t("Sign in with LobsterAI", "使用 LobsterAI 账号登录");
    if (isDevEcoProvider(name)) return t("Sign in with DevEco Code", "使用 DevEco Code 账号登录");
    if (isGeminiUltraProvider(name)) return t("Sign in with Gemini Ultra", "使用 Gemini Ultra 登录");
    return t("Sign in with OpenAI", "使用 OpenAI 账号登录");
}

/**
 * Starts the Kimi Code device-code login. The hint — which carries the device
 * code the user must type into the browser — is delivered through onHint as
 * soon as the device session exists, NOT after the wait resolves: the user can
 * only finish the browser login after seeing the code, so awaiting the wait
 * first would deadlock the flow (the code would never be displayed).
 *
 * Resolves with the login message once WaitKimiCodeOAuth completes.
 */
export async function promptKimiCodeDeviceLogin(t: Translate, onHint: (hint: string) => void): Promise<string> {
    const deviceInfo = await StartKimiCodeOAuth();
    const copied = await copyKimiCodeUserCode(deviceInfo.user_code || "");
    const manualURL = deviceInfo.verification_uri_complete || deviceInfo.verification_uri || "";
    const opened = deviceInfo.browser_opened
        ? t("The browser is open. Confirm the Kimi Code login.", "已打开浏览器，请确认 Kimi Code 登录。")
        : t("The browser did not open. Open this page:", "浏览器未能自动打开，请打开此页面：");
    onHint(`${opened}\n${manualURL}\n${t("Code", "验证码")}: ${deviceInfo.user_code}${copied ? `\n${t("The code is on the clipboard.", "验证码已复制。")}` : ""}`);
    return WaitKimiCodeOAuth();
}

/**
 * Starts the MiniMax Code device-code login for the mainland or global
 * preset. The hint, including the code the user types in the browser, is
 * shown before Wait so the approval can finish.
 */
export async function promptMiniMaxCodeDeviceLogin(providerName: string, t: Translate, onHint: (hint: string) => void): Promise<string> {
    const deviceInfo = await StartMiniMaxCodeOAuth(providerName);
    const copied = await copyKimiCodeUserCode(deviceInfo.user_code || "");
    const manualURL = deviceInfo.verification_uri_complete || deviceInfo.verification_uri || "";
    const opened = deviceInfo.browser_opened
        ? t("The browser is open. Confirm the MiniMax Code login.", "已打开浏览器，请确认 MiniMax Code 登录。")
        : t("The browser did not open. Open this page:", "浏览器未能自动打开，请打开此页面：");
    onHint(`${opened}\n${manualURL}\n${t("Code", "验证码")}: ${deviceInfo.user_code}${copied ? `\n${t("The code is on the clipboard.", "验证码已复制。")}` : ""}`);
    return WaitMiniMaxCodeOAuth();
}

/**
 * Runs the Qoder browser device login. The approval page opens on its own;
 * the hint carries the URL for when the browser could not be opened. Resolves
 * with the login message once WaitQoderOAuth completes.
 */
/** Opens Cursor's deep-link page and waits until the account approves. */
export async function promptCursorBrowserLogin(t: Translate, onHint: (hint: string) => void): Promise<string> {
    const info = await StartCursorOAuth();
    const manualURL = info.auth_url || "";
    const opened = info.browser_opened
        ? t("The browser is open. Approve the Cursor login.", "已打开浏览器，请在页面上允许 Cursor 登录。")
        : t("The browser did not open. Open this page:", "浏览器未能自动打开，请打开此页面：");
    onHint(`${opened}\n${manualURL}`);
    return WaitCursorOAuth();
}

export async function promptQoderBrowserLogin(providerName: string, t: Translate, onHint: (hint: string) => void): Promise<string> {
    const edition = qoderEdition(providerName);
    if (!edition) throw new Error(t("Unknown Qoder edition", "未知的 Qoder 版本"));
    const info = await StartQoderOAuth(edition);
    const manualURL = info.auth_url || "";
    const opened = info.browser_opened
        ? t("The browser is open. Confirm the Qoder login.", "已打开浏览器，请确认 Qoder 登录。")
        : t("The browser did not open. Open this page:", "浏览器未能自动打开，请打开此页面：");
    onHint(`${opened}\n${manualURL}`);
    return WaitQoderOAuth();
}

/**
 * Runs the Trae browser redirect login (国内/国际 realms). The authorization
 * page opens on its own and redirects back to MaClaw's local listener; the
 * hint carries the URL for when the browser could not be opened.
 */
export async function promptTraeBrowserLogin(providerName: string, t: Translate, onHint: (hint: string) => void): Promise<string> {
    const edition = traeEdition(providerName);
    if (!edition) throw new Error(t("Unknown Trae edition", "未知的 Trae 版本"));
    const info = await StartTraeOAuth(edition);
    const manualURL = info.auth_url || "";
    const opened = info.browser_opened
        ? t("The browser is open. Confirm the Trae login.", "已打开浏览器，请登录并授权 Trae。")
        : t("The browser did not open. Open this page:", "浏览器未能自动打开，请打开此页面：");
    onHint(`${opened}\n${manualURL}`);
    return WaitTraeOAuth();
}

/**
 * Runs the LobsterAI browser login. The portal page opens on its own and the
 * desktop redirect comes back to MaClaw's local listener.
 */
export async function promptLobsterAIBrowserLogin(t: Translate, onHint: (hint: string) => void): Promise<string> {
    const info = await StartLobsterAIOAuth();
    const manualURL = info.auth_url || "";
    const opened = info.browser_opened
        ? t("The browser is open. Sign in to LobsterAI.", "已打开浏览器，请登录 LobsterAI。")
        : t("The browser did not open. Open this page:", "浏览器未能自动打开，请打开此页面：");
    onHint(`${opened}\n${manualURL}`);
    return WaitLobsterAIOAuth();
}

/**
 * Runs the DevEco Code browser login. Huawei's approval page opens on its own
 * and redirects back to MaClaw's local listener with a temporary token.
 */
export async function promptDevEcoBrowserLogin(t: Translate, onHint: (hint: string) => void): Promise<string> {
    const info = await StartDevEcoOAuth();
    const manualURL = info.auth_url || "";
    const opened = info.browser_opened
        ? t("The browser is open. Sign in with your HUAWEI ID to authorize DevEco Code.", "已打开浏览器，请使用华为账号登录并授权 DevEco Code。")
        : t("The browser did not open. Open this page:", "浏览器未能自动打开，请打开此页面：");
    onHint(`${opened}\n${manualURL}`);
    return WaitDevEcoOAuth();
}

/**
 * Runs the Gemini Ultra loopback OAuth + PKCE + DPoP login. Empty client
 * credentials fall back to the env or built-in pi OAuth client; the settings
 * dialog passes its current fields as the authoritative values.
 */
export async function promptGeminiUltraBrowserLogin(
    clientID: string,
    clientSecret: string,
    t: Translate,
    onHint: (hint: string) => void,
): Promise<string> {
    const info = await StartGeminiUltraOAuth(clientID.trim(), clientSecret.trim());
    const manualURL = info.auth_url || "";
    const opened = info.browser_opened
        ? t("The browser is open. Approve the Gemini Ultra authorization.", "已打开浏览器，请完成 Gemini Ultra 账号授权。")
        : t("The browser did not open. Open this page:", "浏览器未能自动打开，请打开此页面：");
    onHint(`${opened}\n${manualURL}`);
    return WaitGeminiUltraOAuth();
}

/**
 * Runs the Zhipu (智谱) online login — the same browser flow as the ZCode
 * CLI's "zcode login bigmodel". The approval page opens on its own. The hint
 * is also pushed through setTestResult because the zhipu provider renders the
 * API-key fields (no OAuth hint area), so a browser that failed to open would
 * otherwise leave the user waiting with nothing on screen. Resolves with the
 * login message once WaitZhipuCodingOAuth completes (the backend has already
 * saved the resolved coding-plan API key by then).
 */
export async function promptZhipuBrowserLogin(t: Translate, onHint: (hint: string) => void, setTestResult?: (result: { ok: boolean; msg: string }) => void): Promise<string> {
    const info = await StartZhipuCodingOAuth();
    const manualURL = info.auth_url || "";
    const opened = info.browser_opened
        ? t("The browser is open. Confirm the Zhipu login.", "已打开浏览器，请完成智谱登录授权。")
        : t("The browser did not open. Open this page:", "浏览器未能自动打开，请打开此页面：");
    const hint = `${opened}\n${manualURL}`;
    onHint(hint);
    if (!info.browser_opened) setTestResult?.({ ok: true, msg: hint });
    return WaitZhipuCodingOAuth();
}

/**
 * Runs TigerClaw's local-callback CodeGen SSO without onboarding side effects.
 * Failures are shown rather than silently starting the legacy polling flow,
 * which cannot share the browser's SSO session.
 */
export async function runCodeGenSSOLogin() {
    await StartCodeGenProviderSSOEmbedded();
    return WaitCodeGenSSOResult();
}

type OAuthTestResult = { ok: boolean; msg: string; retryable?: boolean };
type OAuthPrompt = (message: string, title?: string, options?: { placeholder?: string }) => Promise<string | null>;

/**
 * Runs the provider-specific OAuth login flow and resolves with the login
 * message. Resolves `null` when the user cancels mid-flow (e.g. dismissing
 * the Anthropic authorization-code prompt) — the caller must treat `null`
 * as "nothing happened, skip the post-login bookkeeping".
 *
 * Stale-attempt guards are the caller's responsibility: the panel owns the
 * oauthAttemptRef bookkeeping, so it checks staleness once after this
 * resolves and inside onDeviceHint (the device code must never paint over
 * a live attempt's hint).
 */
export async function runProviderOAuthLogin(options: {
    providerName: string;
    oauthClientId?: string;
    oauthClientSecret?: string;
    t: Translate;
    showPrompt: OAuthPrompt;
    onDeviceHint: (hint: string) => void;
    setTestResult: (result: OAuthTestResult | null) => void;
}): Promise<string | null> {
    const { providerName, oauthClientId = "", oauthClientSecret = "", t, showPrompt, onDeviceHint, setTestResult } = options;

    if (providerName === "Anthropic") {
        const info = await StartAnthropicOAuth();
        window.open(info.auth_url, "_blank");
        const code = await showPrompt(
            t(
                "Please paste the Authorization Code shown in the browser page:",
                "请粘贴浏览器页面中显示的授权码 (Authorization Code):",
            ),
            t("Authorization Code", "授权码"),
            {
                placeholder: t("Paste authorization code here", "在此粘贴授权码"),
            },
        );
        if (!code?.trim()) {
            setTestResult({ ok: false, msg: t("Cancelled", "已取消") });
            return null;
        }
        return CompleteAnthropicOAuth(code.trim());
    }
    if (providerName === "GitHub Copilot") {
        const deviceInfo = await StartGitHubCopilotOAuth();
        setTestResult({
            ok: true,
            msg: `请打开 ${deviceInfo.verification_uri} 并输入代码: ${deviceInfo.user_code}`,
        });
        return WaitGitHubCopilotOAuth();
    }
    if (providerName === "xAI-Grok") {
        // The browser opens on accounts.x.ai with the approval already filled in.
        // MaClaw polls until the user allows it, so nothing is pasted back here.
        onDeviceHint(t(
            "The browser is opening. Approve the login there and MaClaw finishes by itself. Do not paste a code.",
            "正在打开浏览器。在页面上点允许即可，这里会自动完成，不用把验证码贴回来。",
        ));
        return StartXAIOAuth();
    }
    if (providerName === "Devin") {
        const pasteEpoch = devinPasteEpoch;
        const start = await StartDevinLogin() as { auth_url?: string; browser_opened?: boolean; AuthURL?: string; BrowserOpened?: boolean };
        const opened = !!(start?.browser_opened || start?.BrowserOpened);
        const authURL = start?.auth_url || start?.AuthURL || "";
        onDeviceHint(opened
            ? t("Devin login page is open. It is saved automatically. If the page shows a token, paste it below.", "已打开 Devin 登录页。授权完成后会自动保存。若页面给出令牌，粘贴到下面。")
            : `${t("The browser did not open. Open this page:", "浏览器未能自动打开，请手动访问：")}\n${authURL}`);
        try {
            return await WaitDevinLogin();
        } catch (err) {
            if (devinPasteEpoch !== pasteEpoch) return null;
            throw err;
        }
    }
    if (isWorkBuddyProvider(providerName)) {
        return StartWorkBuddyOAuth(providerName);
    }
    if (isCursorProvider(providerName)) {
        return promptCursorBrowserLogin(t, onDeviceHint);
    }
    if (isDevEcoProvider(providerName)) {
        return promptDevEcoBrowserLogin(t, onDeviceHint);
    }
    if (isGeminiUltraProvider(providerName)) {
        return promptGeminiUltraBrowserLogin(oauthClientId, oauthClientSecret, t, onDeviceHint);
    }
    if (isKimiCodeProvider(providerName)) {
        return promptKimiCodeDeviceLogin(t, onDeviceHint);
    }
    if (isMiniMaxCodeProvider(providerName)) {
        return promptMiniMaxCodeDeviceLogin(providerName, t, onDeviceHint);
    }
    if (isQoderProvider(providerName)) {
        return promptQoderBrowserLogin(providerName, t, onDeviceHint);
    }
    if (isTraeProvider(providerName)) {
        return promptTraeBrowserLogin(providerName, t, onDeviceHint);
    }
    if (isLobsterAIProvider(providerName)) {
        return promptLobsterAIBrowserLogin(t, onDeviceHint);
    }
    if (isZhipuCodingProvider(providerName)) {
        return promptZhipuBrowserLogin(t, onDeviceHint, setTestResult);
    }
    return StartOpenAIOAuth();
}
