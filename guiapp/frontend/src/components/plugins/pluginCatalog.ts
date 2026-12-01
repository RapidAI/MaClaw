/** One visible catalog row. The signed-in list arrives in a later change. */
export interface PluginCatalogRow {
    id: string;
    name: string;
    pricing: string;
    owned: boolean;
    enterpriseAuthorized?: boolean;
}

/** Buy is only for a visible row the person does not own and that is not free.
 *  Install is for free, owned, or enterprise-authorized rows.
 *  An unowned paid row that the enterprise hub already authorized installs, and does not also show buy.
 */
export function pluginCatalogControls(row: PluginCatalogRow): { buy: boolean; install: boolean } {
    const unownedPaid = !row.owned && row.pricing !== 'free';
    const enterprise = row.enterpriseAuthorized === true;
    if (unownedPaid && !enterprise) return { buy: true, install: false };
    if (row.pricing === 'free' || row.owned || enterprise) return { buy: false, install: true };
    return { buy: false, install: false };
}

/** Catalog confirm names the verified hash. It does not ask the person to accept advanced permissions again. */
export function pluginCatalogHashMessage(sourceSHA256: string): string {
    return [
        '目录安装将按已核验的源码哈希编译。',
        `源码哈希：${sourceSHA256}`,
    ].join('\n');
}

/** Local trust copy. Basic permissions are always listed. Advanced names come from the manifest. */
export function pluginTrustMessage(sourceSHA256: string, advanced: string[]): string {
    const grants = advanced.length > 0 ? advanced.join('\n') : '（无）';
    return [
        '将编译并运行这份源码。这台电脑上的人接受风险。',
        '源码可读，编译结果仍会执行任意代码。',
        `源码哈希：${sourceSHA256}`,
        '基础权限：',
        '注册工具',
        '观察者 hook',
        '可选预览界面',
        '高级权限：',
        grants,
    ].join('\n');
}
