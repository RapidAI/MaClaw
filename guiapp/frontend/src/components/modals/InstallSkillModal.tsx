import { type Dispatch, type SetStateAction, useEffect, useRef, useState } from 'react';
import { InstallSkillDetailed } from '../../../wailsjs/go/main/App';
import { corelib } from '../../../wailsjs/go/models';
import { EventsOn } from '../../../wailsjs/runtime';
import { InstallSkillList } from './InstallSkillList';
import { InstallLocationSelector } from './InstallLocationSelector';
import { InstallSkillFooter } from './InstallSkillFooter';
import { InstallSkillProgress, type SkillInstallProgress } from './InstallSkillProgress';

// Title and skills link styling use var(--theme-success) and var(--theme-primary) in App.css.

type InstallSkillModalProps = {
    config: corelib.AppConfig;
    skills: corelib.Skill[];
    activeTool: string;
    installLocation: 'user' | 'project';
    setInstallLocation: Dispatch<SetStateAction<'user' | 'project'>>;
    installProject: string;
    setInstallProject: Dispatch<SetStateAction<string>>;
    selectedSkillsToInstall: string[];
    setSelectedSkillsToInstall: Dispatch<SetStateAction<string[]>>;
    isBatchInstalling: boolean;
    setIsBatchInstalling: Dispatch<SetStateAction<boolean>>;
    isMarketplaceInstalling: boolean;
    setIsMarketplaceInstalling: Dispatch<SetStateAction<boolean>>;
    t: (key: string) => string;
    switchTool: (tool: string) => void;
    showToastMessage: (message: string, duration?: number) => void;
    onClose: () => void;
};

export const InstallSkillModal = ({
    config,
    skills,
    activeTool,
    installLocation,
    setInstallLocation,
    installProject,
    setInstallProject,
    selectedSkillsToInstall,
    setSelectedSkillsToInstall,
    isBatchInstalling,
    setIsBatchInstalling,
    isMarketplaceInstalling,
    setIsMarketplaceInstalling,
    t,
    switchTool,
    showToastMessage,
    onClose,
}: InstallSkillModalProps) => {
    const [installProgress, setInstallProgress] = useState<SkillInstallProgress | null>(null);
    const closeTimerRef = useRef<number | null>(null);

    useEffect(() => {
        const cleanup = EventsOn('skill-install-progress', (payload: any) => {
            if (!payload || typeof payload !== 'object') return;
            setInstallProgress({
                skill: typeof payload.skill === 'string' ? payload.skill : undefined,
                phase: typeof payload.phase === 'string' ? payload.phase : undefined,
                status: typeof payload.status === 'string' ? payload.status : undefined,
                level: typeof payload.level === 'string' ? payload.level : undefined,
                summary: typeof payload.summary === 'string' ? payload.summary : undefined,
                percent: typeof payload.percent === 'number' && Number.isFinite(payload.percent) ? Math.max(0, Math.min(100, payload.percent)) : undefined,
            });
        });
        return () => {
            cleanup();
            if (closeTimerRef.current !== null) {
                window.clearTimeout(closeTimerRef.current);
                closeTimerRef.current = null;
            }
        };
    }, []);

    const filteredSkills = installLocation === 'project'
        ? skills.filter(s => s.type !== 'address')
        : skills;

    const installSelectedSkills = async () => {
        if (isBatchInstalling) return;
        setIsBatchInstalling(true);
        setInstallProgress({ phase: 'queued', status: 'Preparing selected skills for installation.', percent: 5 });
        let successCount = 0;
        let skippedCount = 0;
        let failCount = 0;

        try {
            let targetProjectPath = '';
            if (installLocation === 'project') {
                const p = config?.projects?.find((proj: any) => proj.id === installProject);
                if (p) targetProjectPath = p.path;
            }

            for (const name of selectedSkillsToInstall) {
                const skill = filteredSkills.find(s => s.name === name);
                if (skill) {
                    setInstallProgress({ skill: skill.name, phase: 'queued', status: 'Queued for install.', percent: 5 });
                    const isCodex = activeTool?.toLowerCase() === 'codex';
                    if (isCodex && skill.type === 'address') {
                        console.warn('Skill ' + skill.name + ' is not supported for ' + activeTool);
                        failCount++;
                        continue;
                    }

                    try {
                        const result = await InstallSkillDetailed(skill.name, skill.description, skill.type, skill.value, installLocation, targetProjectPath, activeTool);
                        const state = String(result?.state || '');
                        if (!result || (state !== 'committed' && state !== 'skipped') || result.cleanup_status !== 'clear' || result.ok !== true) {
                            throw new Error(`install not committed: state=${result?.state || 'unknown'} cleanup_status=${result?.cleanup_status || 'unknown'} reason=${result?.failure_reason || 'unknown'}`);
                        }
                        if (state === 'skipped') skippedCount++;
                        else successCount++;
                    } catch (e) {
                        console.error(e);
                        failCount++;
                    }
                }
            }
        } finally {
            setIsBatchInstalling(false);
        }

        if (failCount > 0) {
            const isCodex = activeTool?.toLowerCase() === 'codex';
            if (isCodex && selectedSkillsToInstall.some(name => filteredSkills.find(s => s.name === name)?.type === 'address')) {
                showToastMessage(t("skillZipOnlyError"));
            } else {
                showToastMessage(successCount + ' installed, ' + skippedCount + ' already current, ' + failCount + ' failed.');
            }
        } else if (skippedCount > 0 && successCount > 0) {
            showToastMessage(successCount + ' installed, ' + skippedCount + ' already current.');
        } else if (skippedCount > 0) {
            showToastMessage(skippedCount + ' already current; no changes required.');
        } else {
            showToastMessage(successCount + ' skills installed successfully.');
        }

        if (closeTimerRef.current !== null) {
            window.clearTimeout(closeTimerRef.current);
        }
        closeTimerRef.current = window.setTimeout(() => {
            closeTimerRef.current = null;
            setInstallProgress(null);
            onClose();
        }, 600);
    };

    return (
        <div className="modal-overlay">
            <div className="modal-content install-skill-modal">
                <div className="modal-header install-skill-modal__header">
                    <h3>{t("selectSkillsToInstall")}</h3>

                    <InstallLocationSelector
                        config={config}
                        installLocation={installLocation}
                        setInstallLocation={setInstallLocation}
                        installProject={installProject}
                        setInstallProject={setInstallProject}
                        t={t}
                    />

                    <button
                        onClick={() => { if (!isBatchInstalling) { onClose(); switchTool('skills'); } }}
                        disabled={isBatchInstalling}
                        className="install-skill-modal__skills-link"
                        title={t("skills")}
                    >
                        {t("skills")}
                    </button>

                    <button onClick={onClose} disabled={isBatchInstalling} className="btn-close install-skill-modal__close">&times;</button>
                </div>
                <InstallSkillList
                    filteredSkills={filteredSkills}
                    selectedSkillsToInstall={selectedSkillsToInstall}
                    setSelectedSkillsToInstall={setSelectedSkillsToInstall}
                    t={t}
                />
                <InstallSkillProgress progress={installProgress} isInstalling={isBatchInstalling} />
                <InstallSkillFooter
                    activeTool={activeTool}
                    selectedSkillsToInstall={selectedSkillsToInstall}
                    isBatchInstalling={isBatchInstalling}
                    isMarketplaceInstalling={isMarketplaceInstalling}
                    setIsMarketplaceInstalling={setIsMarketplaceInstalling}
                    t={t}
                    showToastMessage={showToastMessage}
                    onClose={onClose}
                    onInstallSelected={installSelectedSkills}
                    closeDisabled={isBatchInstalling}
                />
            </div>
        </div>
    );
};
