import { useEffect, useState } from 'react';
import { PatchConfigFields } from '../../../wailsjs/go/main/App';
import { corelib } from '../../../wailsjs/go/models';

type ProjectProxySettingsDialogProps = {
    config: corelib.AppConfig;
    selectedProjectForLaunch: string;
    setConfig: (config: corelib.AppConfig) => void;
    t: (key: string) => string;
    saveLabel: string;
    onClose: () => void;
};

type ProjectProxyDraft = {
    proxy_host: string;
    proxy_port: string;
    proxy_username: string;
    proxy_password: string;
};

const extractProjectProxyDraft = (project: any): ProjectProxyDraft => ({
    proxy_host: project?.proxy_host || '',
    proxy_port: project?.proxy_port || '',
    proxy_username: project?.proxy_username || '',
    proxy_password: project?.proxy_password || '',
});

export const ProjectProxySettingsDialog = ({
    config,
    selectedProjectForLaunch,
    setConfig,
    t,
    saveLabel,
    onClose,
}: ProjectProxySettingsDialogProps) => {
    const selectedProject = config?.projects?.find((p: any) => p.id === selectedProjectForLaunch);
    const [draft, setDraft] = useState<ProjectProxyDraft>(() => extractProjectProxyDraft(selectedProject));

    useEffect(() => {
        setDraft(extractProjectProxyDraft(selectedProject));
        // Only reset draft when switching which project the dialog is editing;
        // background config refreshes must not wipe in-progress inputs.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [selectedProjectForLaunch]);

    const updateDraft = (patch: Partial<ProjectProxyDraft>) => {
        setDraft((prev) => ({ ...prev, ...patch }));
    };

    return (
        <div className="modal-overlay">
            <div className="modal-content project-proxy-modal">
                <div className="project-proxy-modal__header">
                    <h3>
                        {t("proxySettings")}
                    </h3>
                    <button className="modal-close" onClick={onClose}>&times;</button>
                </div>

                {config?.default_proxy_host && (
                    <div className="project-proxy-modal__default">
                        <label className="project-proxy-modal__check">
                            <input
                                type="checkbox"
                                checked={!!selectedProject && !draft.proxy_host}
                                onChange={(e) => {
                                    if (selectedProject && e.target.checked) {
                                        const cleared: ProjectProxyDraft = {
                                            proxy_host: '',
                                            proxy_port: '',
                                            proxy_username: '',
                                            proxy_password: '',
                                        };
                                        setDraft(cleared);
                                        const newProjects = config.projects.map((p: any) =>
                                            p.id === selectedProject.id ? { ...p, ...cleared } : p
                                        );
                                        const newConfig = new corelib.AppConfig({ ...config, projects: newProjects });
                                        setConfig(newConfig);
                                        PatchConfigFields({ projects: newConfig.projects }).catch((err) => console.error('Failed to save project proxy:', err));
                                    }
                                }}
                            />
                            <span>{t("useDefaultProxy")} ({config.default_proxy_host}:{config.default_proxy_port})</span>
                        </label>
                    </div>
                )}

                <div className="project-proxy-modal__row project-proxy-modal__row--host">
                    <div className="project-proxy-modal__field">
                        <label className="form-label project-proxy-modal__label">{t("proxyHost")}</label>
                        <input type="text" className="form-input" spellCheck={false}
                            placeholder={t("proxyHostPlaceholder")}
                            value={draft.proxy_host}
                            onChange={(e) => updateDraft({ proxy_host: e.target.value })}
                        />
                    </div>
                    <div className="project-proxy-modal__field project-proxy-modal__field--port">
                        <label className="form-label project-proxy-modal__label">{t("proxyPort")}</label>
                        <input type="text" className="form-input" spellCheck={false}
                            placeholder={t("proxyPortPlaceholder")}
                            value={draft.proxy_port}
                            onChange={(e) => updateDraft({ proxy_port: e.target.value })}
                        />
                    </div>
                </div>

                <div className="project-proxy-modal__row">
                    <div className="project-proxy-modal__field">
                        <label className="form-label project-proxy-modal__label">{t("proxyUsername")}</label>
                        <input type="text" className="form-input" spellCheck={false} autoComplete="off"
                            value={draft.proxy_username}
                            onChange={(e) => updateDraft({ proxy_username: e.target.value })}
                        />
                    </div>
                    <div className="project-proxy-modal__field">
                        <label className="form-label project-proxy-modal__label">{t("proxyPassword")}</label>
                        <input type="password" className="form-input" autoComplete="new-password"
                            value={draft.proxy_password}
                            onChange={(e) => updateDraft({ proxy_password: e.target.value })}
                        />
                    </div>
                </div>

                <div className="project-proxy-modal__actions">
                    <button className="btn-secondary project-proxy-modal__button" onClick={onClose}>
                        {t("cancel")}
                    </button>
                    <button className="btn-primary" onClick={() => {
                        if (!selectedProject) return;
                        const newProjects = config.projects.map((p: any) =>
                            p.id === selectedProject.id
                                ? { ...p, ...draft, use_proxy: true }
                                : p
                        );
                        const newConfig = new corelib.AppConfig({ ...config, projects: newProjects });
                        setConfig(newConfig);
                        PatchConfigFields({ projects: newConfig.projects }).catch((err) => console.error('Failed to save project proxy:', err));
                    }}>
                        {saveLabel}
                    </button>
                </div>
            </div>
        </div>
    );
};
