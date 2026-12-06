/** @vitest-environment jsdom */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react';

const BrowserOpenURLMock = vi.fn();

vi.mock('../../../wailsjs/runtime', () => ({
    BrowserOpenURL: (...args: unknown[]) => BrowserOpenURLMock(...args),
    EventsOn: vi.fn().mockReturnValue(() => {}),
}));

vi.mock('../../../wailsjs/go/main/App', () => ({
    ReadErrorLog: vi.fn().mockResolvedValue([]),
    ProbeRemoteHub: vi.fn().mockResolvedValue({}),
    GetRemoteRegistrationProfile: vi.fn().mockResolvedValue({}),
    GetHubUserRanking: vi.fn().mockResolvedValue({ error: 'hub not configured' }),
    SendRemoteRegistrationContactCode: vi.fn().mockResolvedValue({ ok: true, code_length: 6, expires_min: 5 }),
    VerifyRemoteRegistrationContactCode: vi.fn().mockResolvedValue({ ok: true }),
    PatchConfigFields: vi.fn().mockResolvedValue({}),
    CreateMobileAuthDesktopQRSession: vi.fn().mockResolvedValue({
        qr_payload: '{"v":2,"type":"maclaw_mobile_desktop_authorization","session_id":"maqr_test","hub_url":"https://hub.example"}',
        expires_at: '2026-07-05T12:00:00Z',
    }),
    GetEmbedAccelInfo: vi.fn().mockResolvedValue({ backend: 'cpu-simd', npu_present: false, gpu_available: false, device: '', reason: 'no NPU/XDNA' }),
    SetEmbedHWAccel: vi.fn().mockResolvedValue({}),
}));

import { AboutPanel } from '../AboutPanel';
import { CreateMobileAuthDesktopQRSession, GetEmbedAccelInfo, GetHubUserRanking, GetRemoteRegistrationProfile, PatchConfigFields, ProbeRemoteHub, SendRemoteRegistrationContactCode, VerifyRemoteRegistrationContactCode } from '../../../wailsjs/go/main/App';

const baseProps = {
    currentIcon: '/logo.png',
    brandInfo: null,
    appVersion: '1.2.3',
    buildNumber: '10001',
    thanksContent: '',
    config: null,
    t: (key: string) => ({
        aboutProductName: 'MaClaw Bedrock',
        slogan: 'Master your code, seize the machine.',
        version: 'Version',
        buildLabel: 'Build',
        author: 'Author',
        businessCooperation: 'Contact: WeChat znsoft',
        aboutUnsetValue: 'Not configured',
        aboutIdentityTitle: 'Hub Identity',
        aboutIdentityDesc: 'Current tenant and registered instance on Hub.',
        aboutNotRegistered: 'Not registered',
        aboutRegisterBtn: 'Register',
        aboutClearBtn: 'Clear',
        aboutMobileAuthQRButton: 'Mobile Auth QR',
        aboutMobileAuthQRTitle: 'Mobile Authentication QR',
        aboutMobileAuthQRDesc: 'Scan with mobile app.',
        aboutMobileAuthQRExpiresAt: 'Expires at {time}',
        aboutMobileAuthQREmpty: 'Hub did not return a QR payload.',
        aboutMobileAuthQRFailed: 'Failed to create mobile authentication QR code.',
        aboutRefreshQRBtn: 'Refresh QR',
        aboutRegisterHub: 'Register to Hub',
        aboutClearRegistration: 'Clear registration and re-register',
        aboutTenantName: 'Tenant',
        aboutRegisteredName: 'Registered Name',
        aboutHubUrl: 'Hub URL',
        aboutHubCenterUrl: 'Hub Center URL',
        aboutAccountEmail: 'Account',
        aboutRegisterPhone: 'Registered Phone',
        aboutRegisterEmail: 'Registered Email',
        aboutSetContactBtn: 'Set',
        aboutSetRegisterPhone: 'Set Registered Phone',
        aboutSetRegisterEmail: 'Set Registered Email',
        aboutContactDialogDesc: 'Complete and verify this registration detail through Hub.',
        aboutRegisterPhonePlaceholder: 'Enter phone number',
        aboutRegisterEmailPlaceholder: 'name@example.com',
        aboutVerifyCode: 'Verification Code',
        aboutVerifyCodePlaceholder: 'Enter code',
        aboutSendCodeBtn: 'Send Code',
        aboutVerifyAndSaveBtn: 'Verify and Save',
        aboutContactCodeSent: '{length}-digit code sent. It expires in {minutes} minutes.',
        aboutContactCodeFailed: 'Failed to send verification code.',
        aboutContactVerified: 'Verified and saved.',
        aboutContactVerifyFailed: 'Verification failed.',
        aboutContactErrorEmailAlreadyRegistered: 'This email is already registered in the current tenant.',
        aboutContactErrorEmailRoutedToAnotherHub: 'This email belongs to another Hub and cannot be bound in the current tenant.',
        aboutContactErrorEmailDomainNotAllowed: 'This email domain is not allowed for the current tenant.',
        aboutContactErrorEmailBindCheckFailed: 'Failed to confirm this email for the current tenant. Please try again later.',
        aboutContactErrorEmailLookupFailed: 'Failed to check whether this email is already registered. Please try again later.',
        aboutContactErrorEmailBindFailed: 'Failed to bind the email. Please try again later.',
        aboutContactErrorPhoneAlreadyRegistered: 'This phone number is already registered in the current tenant.',
        aboutContactErrorPhoneLookupFailed: 'Failed to check whether this phone number is already registered. Please try again later.',
        aboutContactErrorPhoneRouteCheckFailed: 'Failed to confirm this phone number for the current tenant. Please try again later.',
        aboutContactErrorPhoneBindFailed: 'Failed to bind the phone number. Please try again later.',
        aboutContactErrorPhoneUseSmsRegistration: 'Phone verification must use the registration SMS flow. Please send the code again.',
        aboutContactErrorInvalidCode: 'The verification code is incorrect or has expired.',
        aboutContactErrorVerifyLocked: 'Too many failed attempts. Please try again later.',
        aboutContactErrorMailNotConfigured: 'Email verification is not configured for the current tenant.',
        aboutContactErrorMailSendFailed: "Failed to send the email verification code. Please check the current tenant's email configuration.",
        aboutContactErrorCodeGenFailed: 'Failed to generate a verification code. Please try again later.',
        aboutContactErrorPhoneRegistrationDisabled: 'Phone registration is not enabled for the current tenant.',
        aboutContactErrorInvalidEmail: 'Please enter a valid email address.',
        aboutContactErrorInvalidPhoneNumber: 'Please enter a valid phone number.',
        aboutContactErrorInvalidSmsVerifyRequest: 'The SMS verification request is invalid. Please check the phone number or code.',
        aboutContactErrorSmsConfigUnavailable: 'SMS verification configuration is unavailable for the current tenant.',
        aboutContactErrorSmsLimitCheckFailed: 'Failed to check the SMS verification limit. Please try again later.',
        aboutContactErrorSmsSendFailed: "Failed to send the SMS verification code. Please check the current tenant's SMS configuration.",
        aboutContactErrorSmsCheckFailed: 'Failed to verify the SMS code. Please try again later.',
        aboutContactErrorSmsDailyLimitReached: 'The SMS verification limit has been reached. Please try again tomorrow.',
        aboutContactErrorRateLimited: 'Requests are too frequent. Please wait and try again.',
        aboutContactErrorMachineUnauthorized: 'The current machine registration is invalid. Please register again.',
        aboutContactErrorTenantMismatch: 'The current account does not belong to this tenant.',
        aboutContactErrorUserNotFound: 'The current registered user was not found. Please register again.',
        aboutContactErrorInvalidContactKind: 'Please choose email or phone number.',
        aboutMachineId: 'Machine ID',
        remoteActivation: 'Registration',
        remoteActivated: 'Registered',
        aboutTotalOnline: 'Online Time',
        aboutTotalTokens: 'Token Usage',
        aboutRankPrefix: '#',
        aboutRankSuffix: '',
        aboutPeriodMonthly: 'this month',
        quickActionsTitle: 'Quick Actions',
        quickActionsDesc: 'Open official resources, check updates, or report issues.',
        officialWebsite: 'Official Website',
        developerCommunity: 'Developer Community',
        onlineUpdate: 'Online Update',
        installLog: 'View Log',
        memoryHealth: 'Memory Health',
        securityEvents: 'Security Events',
        errorLog: 'Error Log',
        errorLogTitle: 'Error Log',
        errorLogEmpty: 'No errors found in the log.',
        loading: 'Loading',
        cancel: 'Cancel',
        bugReport: 'Problem Feedback',
        problemReport: 'Problem Report',
        codeRepository: 'Code Repository',
        thanks: 'Thanks',
    }[key] ?? key),
    onOpenWebsite: vi.fn(),
    onCheckUpdate: vi.fn(),
    onShowInstallLog: vi.fn(),
    onOpenBugReport: vi.fn(),
    onOpenGithub: vi.fn(),
    onRegister: vi.fn(),
    onClearRegistration: vi.fn(),
};

describe('AboutPanel', () => {
    beforeEach(() => {
        vi.clearAllMocks();
    });

    afterEach(() => {
        cleanup();
    });

    it('renders thanks content at the bottom when provided', () => {
        render(
            <AboutPanel
                {...baseProps}
                thanksContent={'感谢所有贡献者\n\n- Alice\n- Bob'}
            />,
        );

        expect(screen.getByText('Thanks')).toBeTruthy();
        expect(screen.getByText('感谢所有贡献者')).toBeTruthy();
        expect(screen.getByText('Alice')).toBeTruthy();
        expect(screen.getByText('Bob')).toBeTruthy();
    });

    it('uses the shared secondary page surface so About matches the workbench shell', () => {
        const { container } = render(<AboutPanel {...baseProps} />);

        expect(container.querySelector('.about-page.secondary-page-shell')).toBeTruthy();
    });

    it('keeps exactly one problem-report entry (hero action, not a grid repeat)', () => {
        render(<AboutPanel {...baseProps} onOpenProblemReport={vi.fn()} />);

        // The hero actions own 问题反馈; the quick-action grid must not repeat
        // it next to the near-synonymous bugReport (Problem Feedback) tile.
        expect(screen.getAllByText('Problem Report')).toHaveLength(1);
        expect(screen.getByText('Problem Feedback')).toBeTruthy();
    });

    it('renders version and build in the hero specification panel', () => {
        render(<AboutPanel {...baseProps} />);

        const value = screen.getByText('1.2.3');
        expect(value.className).toBe('about-version-cluster__value');
        expect(screen.getByText('Build 10001').className).toBe('about-version-cluster__build');
    });

    it('shows the quick actions description under the card title', () => {
        render(<AboutPanel {...baseProps} />);

        const desc = screen.getByText('Open official resources, check updates, or report issues.');
        expect(desc.className).toBe('about-card-desc');
    });

    it('opens markdown links through BrowserOpenURL', () => {
        render(
            <AboutPanel
                {...baseProps}
                thanksContent={'[thanks link](https://github.com/rapidaicoder/msg/blob/main/thanks.md)'}
            />,
        );

        fireEvent.click(screen.getByText('thanks link'));

        expect(BrowserOpenURLMock).toHaveBeenCalledWith('https://github.com/rapidaicoder/msg/blob/main/thanks.md');
    });

    it('calls the code repository action from the code repository button', () => {
        render(<AboutPanel {...baseProps} />);

        fireEvent.click(screen.getByText('Code Repository'));

        expect(baseProps.onOpenGithub).toHaveBeenCalledTimes(1);
    });

    it('opens the configured HubCenter developer community', () => {
        render(
            <AboutPanel
                {...baseProps}
                config={{ remote_hubcenter_url: 'https://hub.example.com/' } as any}
            />,
        );

        fireEvent.click(screen.getByText('Developer Community'));

        expect(BrowserOpenURLMock).toHaveBeenCalledWith('https://hub.example.com/developer');
    });

    it('keeps the developer community action unavailable for a local HubCenter', () => {
        render(
            <AboutPanel
                {...baseProps}
                config={{ remote_hubcenter_url: 'http://127.0.0.1:65140/' } as any}
            />,
        );

        const button = screen.getByText('Developer Community') as HTMLButtonElement;
        expect(button.disabled).toBe(true);
        expect(BrowserOpenURLMock).not.toHaveBeenCalled();
    });

    it('does not open non-http HubCenter values', () => {
        render(
            <AboutPanel
                {...baseProps}
                config={{ remote_hubcenter_url: 'javascript:alert(1)' } as any}
            />,
        );

        const button = screen.getByText('Developer Community') as HTMLButtonElement;
        expect(button.disabled).toBe(true);
        expect(BrowserOpenURLMock).not.toHaveBeenCalled();
    });

    it('does not expose HubCenter URL credentials to the browser opener', () => {
        render(
            <AboutPanel
                {...baseProps}
                config={{ remote_hubcenter_url: 'https://user:secret@hub.example.com' } as any}
            />,
        );

        const button = screen.getByText('Developer Community') as HTMLButtonElement;
        expect(button.disabled).toBe(true);
        expect(BrowserOpenURLMock).not.toHaveBeenCalled();
    });

    it('renders the bundled display treatment for version 8 in the default brand name', () => {
        render(
            <AboutPanel
                {...baseProps}
                t={(key) => key === 'aboutProductName' ? '码卡龙 8 企缘' : baseProps.t(key)}
            />,
        );

        const versionMark = screen.getByLabelText('8');
        expect(versionMark.classList.contains('brand-version-mark')).toBe(true);
        expect(screen.getByRole('heading', { name: '码卡龙 8 企缘' })).toBeTruthy();
    });

    it('does not show a hardware-accel badge when instance backend is cpu-simd', async () => {
        vi.mocked(GetEmbedAccelInfo).mockResolvedValue({ backend: 'cpu-simd', npu_present: false, gpu_available: false, device: '', reason: 'no NPU/XDNA' });
        render(
            <AboutPanel
                {...baseProps}
                t={(key) => key === 'aboutHwAccelBadge' ? 'NPU' : baseProps.t(key)}
            />,
        );
        await waitFor(() => expect(GetEmbedAccelInfo).toHaveBeenCalled());
        expect(screen.queryByText('NPU')).toBeNull();
    });

    it('shows a hardware-accel badge after the product title when backend is amd-npu', async () => {
        vi.mocked(GetEmbedAccelInfo).mockResolvedValue({ backend: 'amd-npu', npu_present: true, gpu_available: false, device: 'AMD IPU', reason: 'NPU/XDNA present' });
        render(
            <AboutPanel
                {...baseProps}
                t={(key) => {
                    if (key === 'aboutProductName') return 'MaClaw Bedrock';
                    if (key === 'aboutHwAccelBadge') return 'NPU';
                    return baseProps.t(key);
                }}
            />,
        );
        await waitFor(() => expect(screen.getByText('NPU')).toBeTruthy());
        const heading = screen.getByRole('heading');
        expect(heading.textContent).toContain('NPU');
    });

    it('shows a hardware-accel badge when the GPU backend is active', async () => {
        vi.mocked(GetEmbedAccelInfo).mockResolvedValue({ backend: 'vulkan', npu_present: false, gpu_available: true, device: 'AMD Radeon 780M', reason: 'qwen3 runs on the Vulkan GPU' });
        render(
            <AboutPanel
                {...baseProps}
                t={(key) => key === 'aboutHwAccelBadge' ? 'HW Accel' : baseProps.t(key)}
            />,
        );
        await waitFor(() => expect(screen.getByText('HW Accel')).toBeTruthy());
        expect(screen.getByRole('heading').textContent).toContain('HW Accel');
    });

    it('hides the badge when NPU is present but instance backend is cpu-simd (switch off)', async () => {
        vi.mocked(GetEmbedAccelInfo).mockResolvedValue({ backend: 'cpu-simd', npu_present: true, gpu_available: false, device: 'AMD IPU', reason: 'hw accel switch off' });
        render(
            <AboutPanel
                {...baseProps}
                t={(key) => key === 'aboutHwAccelBadge' ? 'NPU' : baseProps.t(key)}
            />,
        );
        await waitFor(() => expect(GetEmbedAccelInfo).toHaveBeenCalled());
        expect(screen.queryByText('NPU')).toBeNull();
    });

    it('renders the QAgent product name with the version 8 display treatment', () => {
        render(
            <AboutPanel
                {...baseProps}
                lang="zh-Hans"
                brandInfo={{
                    id: 'qianxin',
                    displayName: 'QAgent',
                    displayNameCN: '虎爪',
                    slogan: 'AI Native 组织操作系统',
                    author: 'Dr. Daniel',
                    businessContact: 'Contact: QianXin',
                    websiteURL: 'https://www.qianxin.com',
                    githubURL: '',
                    iconPath: 'assets/qianxin.png',
                }}
            />,
        );

        const versionMark = screen.getByLabelText('8');
        expect(versionMark.classList.contains('brand-version-mark')).toBe(true);
        expect(screen.getByRole('heading', { name: '虎爪 8 企缘' })).toBeTruthy();
        expect(screen.getByText('AI Native 组织操作系统')).toBeTruthy();
    });

    it('replaces the Chinese brand slogan and contact in Mongolian', () => {
        render(
            <AboutPanel
                {...baseProps}
                lang="mn"
                t={(key) => {
                    if (key === 'slogan') return 'AI Native байгууллагын үйлдлийн систем';
                    if (key === 'author') return 'Зохиогч';
                    if (key === 'businessCooperation') return 'Холбоо барих: WeChat znsoft';
                    if (key === 'aboutProductName') return 'MaClaw 8';
                    return baseProps.t(key);
                }}
                brandInfo={{
                    id: 'maclaw',
                    displayName: 'MaClaw',
                    displayNameCN: '码卡龙',
                    slogan: 'AI Native 组织操作系统',
                    author: 'Dr. Daniel',
                    businessContact: '联系信息：微信 znsoft',
                    websiteURL: 'https://www.maclaw.top',
                    githubURL: 'https://github.com/nicedoc/maclaw',
                    iconPath: 'build/appicon.png',
                }}
            />,
        );

        expect(screen.getByText('AI Native байгууллагын үйлдлийн систем')).toBeTruthy();
        expect(screen.getByText('Холбоо барих: WeChat znsoft')).toBeTruthy();
        expect(screen.getByText('Зохиогч: Dr. Daniel')).toBeTruthy();
        expect(screen.getByLabelText('8').classList.contains('brand-version-mark')).toBe(true);
        expect(screen.getByRole('heading', { name: 'MaClaw 8' })).toBeTruthy();
        expect(screen.queryByText('AI Native 组织操作系统')).toBeNull();
        expect(screen.queryByText('联系信息：微信 znsoft')).toBeNull();
        expect(screen.queryByText('企缘')).toBeNull();
    });

    it('uses the Latin OEM name and translates a non-default contact in Mongolian', () => {
        render(
            <AboutPanel
                {...baseProps}
                lang="mn"
                t={(key) => key === 'businessCooperation' ? 'Холбоо барих: WeChat znsoft' : baseProps.t(key)}
                brandInfo={{
                    id: 'qianxin',
                    displayName: 'TigerClaw',
                    displayNameCN: '虎爪',
                    slogan: 'AI Native 组织操作系统',
                    author: 'Dr. Daniel',
                    businessContact: '联系信息：QianXin',
                    websiteURL: 'https://www.qianxin.com',
                    githubURL: '',
                    iconPath: 'assets/qianxin.png',
                }}
            />,
        );

        expect(screen.getByRole('heading', { name: 'TigerClaw 8' })).toBeTruthy();
        expect(screen.getByText('Холбоо барих: QianXin')).toBeTruthy();
        expect(screen.queryByText('虎爪')).toBeNull();
        expect(screen.queryByText('企缘')).toBeNull();
        expect(screen.queryByText('联系信息：QianXin')).toBeNull();
    });

    it('renders the MetaStaff product name with the version 8 display treatment', () => {
        render(
            <AboutPanel
                {...baseProps}
                lang="zh-Hans"
                brandInfo={{
                    id: 'metastaff',
                    displayName: 'MetaStaff',
                    displayNameCN: '智员',
                    slogan: 'AI Native 组织操作系统',
                    author: 'Dr. Daniel',
                    businessContact: 'Contact: WeChat znsoft',
                    websiteURL: 'https://www.maclaw.top',
                    githubURL: 'https://github.com/nicedoc/maclaw',
                    iconPath: 'build/appicon.png',
                }}
            />,
        );

        const versionMark = screen.getByLabelText('8');
        expect(versionMark.classList.contains('brand-version-mark')).toBe(true);
        expect(screen.getByRole('heading', { name: '智员 8 企缘' })).toBeTruthy();
        expect(screen.getByText('AI Native 组织操作系统')).toBeTruthy();
    });

    it('composes an unknown OEM product name from displayNameCN and the generation mark', () => {
        render(
            <AboutPanel
                {...baseProps}
                brandInfo={{
                    id: 'future-oem',
                    displayName: 'Future',
                    displayNameCN: '新牌',
                    slogan: 'AI Native 组织操作系统',
                    author: 'Dr. Daniel',
                    businessContact: 'Contact: WeChat znsoft',
                    websiteURL: 'https://www.maclaw.top',
                    githubURL: 'https://github.com/nicedoc/maclaw',
                    iconPath: 'build/appicon.png',
                }}
            />,
        );

        expect(screen.getByRole('heading', { name: '新牌 8 企缘' })).toBeTruthy();
        expect(screen.getByLabelText('8').classList.contains('brand-version-mark')).toBe(true);
    });

    it('uses the traditional generation mark for OEM names when the locale default is traditional', () => {
        render(
            <AboutPanel
                {...baseProps}
                t={(key) => key === 'aboutProductName' ? '碼卡龍 8 企緣' : baseProps.t(key)}
                brandInfo={{
                    id: 'qianxin',
                    displayName: 'QAgent',
                    displayNameCN: '虎爪',
                    slogan: 'AI Native 组织操作系统',
                    author: 'Dr. Daniel',
                    businessContact: 'Contact: QianXin',
                    websiteURL: 'https://www.qianxin.com',
                    githubURL: '',
                    iconPath: 'assets/qianxin.png',
                }}
            />,
        );

        expect(screen.getByRole('heading', { name: '虎爪 8 企緣' })).toBeTruthy();
    });

    it('renders current tenant and registered hub instance name', () => {
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_email: 'dev@example.com', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        expect(screen.getByText('Acme Team')).toBeTruthy();
        expect(screen.getByText('Build Desk')).toBeTruthy();
        expect(screen.getByText('https://hub.example')).toBeTruthy();
    });

    it('shows setup actions for missing registration contact details and verifies email', async () => {
        const onRegistrationContactUpdated = vi.fn();
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} onRegistrationContactUpdated={onRegistrationContactUpdated} />);

        const setButtons = screen.getAllByText('Set');
        expect(setButtons.length).toBeGreaterThanOrEqual(2);

        fireEvent.click(setButtons[1]);
        fireEvent.change(screen.getByPlaceholderText('name@example.com'), { target: { value: 'dev@example.com' } });
        fireEvent.click(screen.getByText('Send Code'));

        await waitFor(() => expect(SendRemoteRegistrationContactCode).toHaveBeenCalledWith('email', 'dev@example.com'));

        fireEvent.change(screen.getByPlaceholderText('Enter code'), { target: { value: '123456' } });
        fireEvent.click(screen.getByText('Verify and Save'));

        await waitFor(() => expect(VerifyRemoteRegistrationContactCode).toHaveBeenCalledWith('email', 'dev@example.com', '123456'));
        expect(onRegistrationContactUpdated).toHaveBeenCalledTimes(1);
    });

    it('does not refresh registration contact details when verification fails', async () => {
        const onRegistrationContactUpdated = vi.fn();
        vi.mocked(VerifyRemoteRegistrationContactCode).mockRejectedValueOnce(new Error('INVALID_VERIFY_CODE: bad code'));
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} onRegistrationContactUpdated={onRegistrationContactUpdated} />);

        const setButtons = screen.getAllByText('Set');
        fireEvent.click(setButtons[1]);
        fireEvent.change(screen.getByPlaceholderText('name@example.com'), { target: { value: 'dev@example.com' } });
        fireEvent.click(screen.getByText('Send Code'));
        await screen.findByText('6-digit code sent. It expires in 5 minutes.');

        fireEvent.change(screen.getByPlaceholderText('Enter code'), { target: { value: '000000' } });
        fireEvent.click(screen.getByText('Verify and Save'));

        expect(await screen.findByText('The verification code is incorrect or has expired.')).toBeTruthy();
        expect(onRegistrationContactUpdated).not.toHaveBeenCalled();
    });

    it('localizes registration contact backend error codes', async () => {
        vi.mocked(SendRemoteRegistrationContactCode).mockRejectedValueOnce(new Error('EMAIL_ALREADY_REGISTERED: Email is already registered'));
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        const setButtons = screen.getAllByText('Set');
        fireEvent.click(setButtons[1]);
        fireEvent.change(screen.getByPlaceholderText('name@example.com'), { target: { value: 'dev@example.com' } });
        fireEvent.click(screen.getByText('Send Code'));

        expect(await screen.findByText('This email is already registered in the current tenant.')).toBeTruthy();
        expect(screen.queryByText(/EMAIL_ALREADY_REGISTERED/)).toBeNull();
    });

    it('localizes email route errors from the current tenant check', async () => {
        vi.mocked(SendRemoteRegistrationContactCode).mockRejectedValueOnce(new Error('EMAIL_ROUTED_TO_ANOTHER_HUB: hub_other'));
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        const setButtons = screen.getAllByText('Set');
        fireEvent.click(setButtons[1]);
        fireEvent.change(screen.getByPlaceholderText('name@example.com'), { target: { value: 'dev@example.com' } });
        fireEvent.click(screen.getByText('Send Code'));

        expect(await screen.findByText('This email belongs to another Hub and cannot be bound in the current tenant.')).toBeTruthy();
        expect(screen.queryByText(/EMAIL_ROUTED_TO_ANOTHER_HUB/)).toBeNull();
    });

    it('localizes email verification delivery failures', async () => {
        vi.mocked(SendRemoteRegistrationContactCode).mockRejectedValueOnce(new Error('MAIL_SEND_FAILED: smtp rejected recipient'));
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        const setButtons = screen.getAllByText('Set');
        fireEvent.click(setButtons[1]);
        fireEvent.change(screen.getByPlaceholderText('name@example.com'), { target: { value: 'dev@example.com' } });
        fireEvent.click(screen.getByText('Send Code'));

        expect(await screen.findByText("Failed to send the email verification code. Please check the current tenant's email configuration.")).toBeTruthy();
        expect(screen.queryByText(/MAIL_SEND_FAILED/)).toBeNull();
    });

    it('localizes phone contact SMS send failures', async () => {
        vi.mocked(SendRemoteRegistrationContactCode).mockRejectedValueOnce(new Error('SMS_VERIFY_SEND_FAILED: provider rejected template'));
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        const setButtons = screen.getAllByText('Set');
        fireEvent.click(setButtons[0]);
        fireEvent.change(screen.getByPlaceholderText('Enter phone number'), { target: { value: '17090134628' } });
        fireEvent.click(screen.getByText('Send Code'));

        expect(await screen.findByText("Failed to send the SMS verification code. Please check the current tenant's SMS configuration.")).toBeTruthy();
        expect(screen.queryByText(/SMS_VERIFY_SEND_FAILED/)).toBeNull();
    });

    it('localizes local contact validation failures', async () => {
        vi.mocked(SendRemoteRegistrationContactCode).mockRejectedValueOnce(new Error('INVALID_EMAIL: valid email is required'));
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_mobile: '17090134628', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' } as any} />);

        fireEvent.click(screen.getByText('Set'));
        fireEvent.change(screen.getByPlaceholderText('name@example.com'), { target: { value: 'not-an-email' } });
        fireEvent.click(screen.getByText('Send Code'));

        expect(await screen.findByText('Please enter a valid email address.')).toBeTruthy();
        expect(screen.queryByText(/INVALID_EMAIL/)).toBeNull();
    });

    it('treats phone account identity as registered phone, not registered email', () => {
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_email: 'phone:19900001111', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        expect(screen.getByText('19900001111')).toBeTruthy();
        expect(screen.queryByText('phone:19900001111')).toBeNull();
        expect(screen.getAllByText('Set').length).toBeGreaterThanOrEqual(1);
    });

    it('shows mobile auth QR action before clear for registered phone accounts', async () => {
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_email: 'phone:19900001111', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        const mobileButton = screen.getByText('Mobile Auth QR');
        const clearButton = screen.getByText('Clear');
        expect(mobileButton.compareDocumentPosition(clearButton) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

        fireEvent.click(mobileButton);

        await waitFor(() => expect(CreateMobileAuthDesktopQRSession).toHaveBeenCalledTimes(1));
        expect(await screen.findByText('Mobile Authentication QR')).toBeTruthy();
        const expiresLabel = await screen.findByText(/Expires at /);
        expect(expiresLabel.textContent).toMatch(/Expires at /);
        // Locale formatting may rewrite the ISO timestamp; keep the dialog usable either way.
        expect(expiresLabel.textContent?.length || 0).toBeGreaterThan('Expires at '.length);
    });

    it('shows mobile auth QR action for registered accounts without a phone', () => {
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_email: 'dev@example.com', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        expect(screen.getByText('Mobile Auth QR')).toBeTruthy();
    });

    it('hydrates missing registered phone from logged-in hub profile before public probe', async () => {
        vi.mocked(GetRemoteRegistrationProfile).mockResolvedValueOnce({ ok: true, tenant_name: 'Acme Team', phone_number: '17090134628' });

        render(<AboutPanel {...baseProps} config={{ remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_email: 'dev@example.com', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        expect(await screen.findByText('17090134628')).toBeTruthy();
        await waitFor(() => expect(GetRemoteRegistrationProfile).toHaveBeenCalledTimes(1));
        expect(ProbeRemoteHub).not.toHaveBeenCalled();
    });

    it('hydrates missing registered phone from hub probe for email accounts', async () => {
        vi.mocked(ProbeRemoteHub).mockResolvedValueOnce({ invitation_code_required: false, tenant_name: 'Acme Team', phone_number: '17090134628' });
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_email: 'dev@example.com', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        expect(await screen.findByText('17090134628')).toBeTruthy();
        await waitFor(() => expect(PatchConfigFields).toHaveBeenCalledWith({ remote_mobile: '17090134628' }));
    });

    it('probes tenant metadata with a phone account identity', async () => {
        render(<AboutPanel {...baseProps} config={{ remote_hub_url: 'https://hub.example', remote_email: 'phone:19900001111', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        await waitFor(() => expect(ProbeRemoteHub).toHaveBeenCalledWith('https://hub.example', 'phone:19900001111'));
    });

    it('shows monthly ranking rows for a newly registered user with zero usage', async () => {
        vi.mocked(GetHubUserRanking).mockResolvedValueOnce({
            total_tokens: 0,
            duration_seconds: 0,
            token_rank: 0,
            duration_rank: 0,
            total_users: 0,
            period: 'monthly',
        });

        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Build Desk', remote_hub_url: 'https://hub.example', remote_email: 'dev@example.com', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        await waitFor(() => {
            expect(GetHubUserRanking).toHaveBeenCalled();
        });
        expect(screen.getByText((_, element) => element?.tagName === 'DT' && element.textContent?.includes('Online Time') === true)).toBeTruthy();
        expect(screen.getByText((_, element) => element?.tagName === 'DT' && element.textContent?.includes('Token Usage') === true)).toBeTruthy();
    });

    it('uses saved machine name when hub nickname is not available', () => {
        render(<AboutPanel {...baseProps} config={{ remote_tenant_id: 'tenant_acme', remote_machine_name: 'workstation-01', remote_machine_id: 'm_123', remote_machine_token: 'mt_123' }} />);

        expect(screen.getByText('tenant_acme')).toBeTruthy();
        expect(screen.getByText('workstation-01')).toBeTruthy();
    });

    it('does not show stale hub nickname when machine is not registered', () => {
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Old Desk' }} />);

        expect(screen.getByText('Acme Team')).toBeTruthy();
        expect(screen.queryByText('Old Desk')).toBeNull();
        expect(screen.getAllByText('Not configured').length).toBeGreaterThan(0);
    });

    it('does not show registered state when machine token is missing', () => {
        render(<AboutPanel {...baseProps} config={{ remote_tenant_name: 'Acme Team', remote_nickname: 'Old Desk', remote_machine_id: 'm_123' }} />);

        expect(screen.getAllByText('Not registered').length).toBeGreaterThan(0);
        expect(screen.queryByText('Old Desk')).toBeNull();
    });

    it('refreshes probed tenant when hub identity changes', async () => {
        vi.mocked(ProbeRemoteHub)
            .mockResolvedValueOnce({ invitation_code_required: false, tenant_name: 'Team One' })
            .mockResolvedValueOnce({ invitation_code_required: false, tenant_name: 'Team Two' });

        const { rerender } = render(<AboutPanel {...baseProps} config={{ remote_hub_url: 'https://hub-one.example', remote_email: 'dev@example.com' }} />);

        expect(await screen.findByText('Team One')).toBeTruthy();

        rerender(<AboutPanel {...baseProps} config={{ remote_hub_url: 'https://hub-two.example', remote_email: 'dev@example.com' }} />);

        await waitFor(() => {
            expect(ProbeRemoteHub).toHaveBeenLastCalledWith('https://hub-two.example', 'dev@example.com');
        });
        expect(await screen.findByText('Team Two')).toBeTruthy();
    });

    it('refreshes probed tenant when phone registration identity changes', async () => {
        vi.mocked(ProbeRemoteHub)
            .mockResolvedValueOnce({ invitation_code_required: false, tenant_name: 'Phone Team One' })
            .mockResolvedValueOnce({ invitation_code_required: false, tenant_name: 'Phone Team Two' });

        const { rerender } = render(<AboutPanel {...baseProps} config={{ remote_hub_url: 'https://hub.example', remote_mobile: '19900001111' } as any} />);

        expect(await screen.findByText('Phone Team One')).toBeTruthy();

        rerender(<AboutPanel {...baseProps} config={{ remote_hub_url: 'https://hub.example', remote_mobile: '19900002222' } as any} />);

        await waitFor(() => {
            expect(ProbeRemoteHub).toHaveBeenLastCalledWith('https://hub.example', 'phone:19900002222');
        });
        expect(await screen.findByText('Phone Team Two')).toBeTruthy();
    });

    it('hides thanks section when content is empty', () => {
        render(<AboutPanel {...baseProps} thanksContent="   " />);

        expect(screen.queryByText('Thanks')).toBeNull();
    });
});
