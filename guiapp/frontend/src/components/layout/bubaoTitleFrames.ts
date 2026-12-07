import stand from '../../assets/images/bubao-title/stand.png';
import walk01 from '../../assets/images/bubao-title/walk-01.png';
import walk02 from '../../assets/images/bubao-title/walk-02.png';
import walk03 from '../../assets/images/bubao-title/walk-03.png';
import walk04 from '../../assets/images/bubao-title/walk-04.png';
import walk05 from '../../assets/images/bubao-title/walk-05.png';
import walk06 from '../../assets/images/bubao-title/walk-06.png';
import walk07 from '../../assets/images/bubao-title/walk-07.png';
import walk08 from '../../assets/images/bubao-title/walk-08.png';
import rest01 from '../../assets/images/bubao-title/rest-01.png';
import rest02 from '../../assets/images/bubao-title/rest-02.png';
import rest03 from '../../assets/images/bubao-title/rest-03.png';
import rest04 from '../../assets/images/bubao-title/rest-04.png';
import rest05 from '../../assets/images/bubao-title/rest-05.png';
import rest06 from '../../assets/images/bubao-title/rest-06.png';
import rest07 from '../../assets/images/bubao-title/rest-07.png';
import rest08 from '../../assets/images/bubao-title/rest-08.png';
import turn01 from '../../assets/images/bubao-title/turn-01.png';
import turn02 from '../../assets/images/bubao-title/turn-02.png';
import turn03 from '../../assets/images/bubao-title/turn-03.png';
import turn04 from '../../assets/images/bubao-title/turn-04.png';
import turn05 from '../../assets/images/bubao-title/turn-05.png';
import turn06 from '../../assets/images/bubao-title/turn-06.png';
import bend01 from '../../assets/images/bubao-title/bend-01.png';
import bend02 from '../../assets/images/bubao-title/bend-02.png';
import bend03 from '../../assets/images/bubao-title/bend-03.png';
import bend04 from '../../assets/images/bubao-title/bend-04.png';
import bend05 from '../../assets/images/bubao-title/bend-05.png';
import bend06 from '../../assets/images/bubao-title/bend-06.png';
import jump01 from '../../assets/images/bubao-title/jump-01.png';
import jump02 from '../../assets/images/bubao-title/jump-02.png';
import jump03 from '../../assets/images/bubao-title/jump-03.png';
import jump04 from '../../assets/images/bubao-title/jump-04.png';
import jump05 from '../../assets/images/bubao-title/jump-05.png';
import jump06 from '../../assets/images/bubao-title/jump-06.png';
import type { StrollPhase } from './bubaoTitleStroll';

/** Stand pose between walks. Sampled from the ragdoll idle breathe clip. */
export const bubaoTitleStand = stand;

/**
 * One walk cycle, in order. These are the rig's walk_loop (legs, arms,
 * torso) cropped to one shared box. The title player supplies the travel;
 * the frames only supply the step.
 */
export const bubaoTitleWalk = [walk01, walk02, walk03, walk04, walk05, walk06, walk07, walk08];

/** She sits the rest clip down: eyes ease shut, then she stands back up. */
export const bubaoTitleRest = [rest01, rest02, rest03, rest04, rest05, rest06, rest07, rest08];

/** Head turns to her left. The player flips direction when this clip ends. */
export const bubaoTitleTurn = [turn01, turn02, turn03, turn04, turn05, turn06];

export const bubaoTitleBend = [bend01, bend02, bend03, bend04, bend05, bend06];

export const bubaoTitleJump = [jump01, jump02, jump03, jump04, jump05, jump06];

const ACT_FRAMES: Partial<Record<StrollPhase, readonly string[]>> = {
    rest: bubaoTitleRest,
    turn: bubaoTitleTurn,
    bend: bubaoTitleBend,
    jump: bubaoTitleJump,
};

export function bubaoTitleFrame(phase: StrollPhase, frame: number): string {
    const act = ACT_FRAMES[phase];
    if (act) return act[frame] ?? bubaoTitleStand;
    if (frame < 0 || phase === 'pause') return bubaoTitleStand;
    return bubaoTitleWalk[frame] ?? bubaoTitleStand;
}

export const bubaoTitlePreload = [
    bubaoTitleStand,
    ...bubaoTitleWalk,
    ...bubaoTitleRest,
    ...bubaoTitleTurn,
    ...bubaoTitleBend,
    ...bubaoTitleJump,
];
