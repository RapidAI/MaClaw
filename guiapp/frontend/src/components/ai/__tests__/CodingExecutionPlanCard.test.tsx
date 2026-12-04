import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { CodingExecutionPlanCard } from '../aiCodingWorkbenchMiniPanels';
import { lightTheme } from '../aiAssistantPanelTheme';

// Model plans are markdown (## 目标 / ### T1: …): the read-only card must go
// through the transcript markdown painter, not show the raw markers.
describe('CodingExecutionPlanCard', () => {
    it('renders the read-only plan as markdown', () => {
        const { container } = render(
            <CodingExecutionPlanCard
                executionPlan={'**目标**: 开发一个贪吃蛇\n\n### T1: 创建页面骨架 index.html\n\n描述: 建立项目结构。'}
                pendingApproval={false}
                pendingPlanEditing={false}
                pendingPlanSaving={false}
                pendingPlanDraft=""
                setPendingPlanDraft={vi.fn()}
                onSavePlanEdit={vi.fn()}
                lang="zh"
                t={lightTheme}
            />
        );

        // Bold and headings became markup, not literal ** / ### text.
        expect(container.querySelector('.aap-plan-text strong')?.textContent).toBe('目标');
        expect(screen.getByText('T1: 创建页面骨架 index.html')).toBeTruthy();
        const body = container.querySelector('.aap-plan-text')?.textContent || '';
        expect(body).not.toContain('###');
        expect(body).not.toContain('**');
    });

    it('re-renders markdown when the plan text is revised', () => {
        const { container, rerender } = render(
            <CodingExecutionPlanCard
                executionPlan={'**目标**: 开发一个贪吃蛇'}
                pendingApproval={false}
                pendingPlanEditing={false}
                pendingPlanSaving={false}
                pendingPlanDraft=""
                setPendingPlanDraft={vi.fn()}
                onSavePlanEdit={vi.fn()}
                lang="zh"
                t={lightTheme}
            />
        );
        expect(container.querySelector('.aap-plan-text')?.textContent).toContain('贪吃蛇');

        rerender(
            <CodingExecutionPlanCard
                executionPlan={'**目标**: 重构成模板引擎'}
                pendingApproval={false}
                pendingPlanEditing={false}
                pendingPlanSaving={false}
                pendingPlanDraft=""
                setPendingPlanDraft={vi.fn()}
                onSavePlanEdit={vi.fn()}
                lang="zh"
                t={lightTheme}
            />
        );
        expect(container.querySelector('.aap-plan-text')?.textContent).toContain('模板引擎');
        expect(container.querySelector('.aap-plan-text')?.textContent).not.toContain('贪吃蛇');
    });

    it('keeps the editing textarea while pending edit, not markdown', () => {
        render(
            <CodingExecutionPlanCard
                executionPlan={'**目标**: 开发一个贪吃蛇'}
                pendingApproval
                pendingPlanEditing
                pendingPlanSaving={false}
                pendingPlanDraft="T1: …"
                setPendingPlanDraft={vi.fn()}
                onSavePlanEdit={vi.fn()}
                lang="zh"
                t={lightTheme}
            />
        );

        expect(screen.getByTestId('coding-pending-plan-draft')).toBeTruthy();
        expect(screen.queryByText('T1: 创建页面骨架 index.html')).toBeNull();
    });
});
