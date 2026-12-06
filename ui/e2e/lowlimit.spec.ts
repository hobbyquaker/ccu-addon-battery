import {expect, test, type Page} from '@playwright/test';

// The low level's source on the device page: the LOW_BAT_LIMIT set on the device (WRC2B: 2.1 V,
// read from its MASTER paramset) wins over the battery table (WRC2A: 2.2 V) and over the level of
// the user's own chemistry; the user's own low level wins over all of them.

const API = 'api/v1';
const H = {'X-CCU-Addon-Request': '1'};

async function openDevice(page: Page, address: string) {
    await page.goto('./');
    await page.getByRole('button', {name: address, exact: true}).click();
    await expect(page.getByTestId('device-detail')).toBeVisible();
}

test.afterAll(async ({request}) => {
    await request.delete(`${API}/devices/HmIP-RF/WRC2B/override`, {headers: H});
});

test('the low level: set on the device, from the table, or the own setting', async ({page, request}) => {
    // the limit is read shortly after the start
    await expect
        .poll(async () => {
            const devs = (await (await request.get(`${API}/devices`)).json()).devices as {address: string; profile: {low?: number; low_source?: string; low_table?: number}}[];
            return devs.find((d) => d.address === 'WRC2B')?.profile;
        })
        .toMatchObject({low: 2.1, low_source: 'device', low_table: 2.2});

    await openDevice(page, 'WRC2B');
    const origin = page.getByTestId('low-origin');
    await expect(page.getByTestId('levels')).toContainText('2,10 V');
    await expect(origin).toHaveText('(leer: am Gerät eingestellt, Batterietabelle 2,20 V)');
    await expect(origin).toHaveAttribute('data-source', 'device');

    await openDevice(page, 'WRC2A');
    await expect(page.getByTestId('levels')).toContainText('2,20 V');
    await expect(page.getByTestId('low-origin')).toHaveText('(leer: aus der Batterietabelle)');

    // rechargeables in WRC2B: the device's limit still wins, the cells' level is named beside it
    expect((await request.put(`${API}/devices/HmIP-RF/WRC2B/override`, {headers: H, data: {chemistry: 'nimh'}})).ok()).toBe(true);
    await openDevice(page, 'WRC2B');
    await expect(page.getByTestId('levels')).toContainText('2,10 V');
    await expect(page.getByTestId('low-origin')).toHaveText('(leer: am Gerät eingestellt, eigene Batterien 2,20 V)');
    await expect(page.getByTestId('low-origin')).toHaveAttribute('data-source', 'device');

    // an own low level in the editor wins over everything
    await page.getByTestId('edit-batteries').click();
    const ed = page.getByTestId('battery-editor');
    await ed.getByTestId('editor-low').fill('20');
    await expect(ed.getByTestId('editor-save')).toBeDisabled();
    await ed.getByTestId('editor-low').fill('2.3');
    await ed.getByTestId('editor-save').click();
    await expect(ed).toBeHidden();
    await expect(page.getByTestId('levels')).toContainText('2,30 V');
    await expect(page.getByTestId('low-origin')).toHaveText('(leer: eigener Wert)');
    await expect(page.getByTestId('low-origin')).toHaveAttribute('data-source', 'user');
    const ov = (await (await request.get(`${API}/devices/HmIP-RF/WRC2B/override`)).json()).override;
    expect(ov).toEqual({chemistry: 'nimh', low: 2.3});

    // emptied: automatic again
    await page.getByTestId('edit-batteries').click();
    await expect(ed.getByTestId('editor-low')).toHaveValue('2.3');
    await ed.getByTestId('editor-low').fill('');
    await ed.getByTestId('editor-save').click();
    await expect(ed).toBeHidden();
    await expect(page.getByTestId('low-origin')).toHaveAttribute('data-source', 'device');
});
