import {expect, test, type Page} from '@playwright/test';

// The low level's source on the device page: the LOW_BAT_LIMIT set on the device (WRC2B: 2.1 V,
// read from its MASTER paramset) wins over the battery table (WRC2A: 2.2 V), and the user's own
// chemistry wins over both.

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

    // rechargeables in WRC2B: the levels follow the cells, the device's limit no longer applies
    expect((await request.put(`${API}/devices/HmIP-RF/WRC2B/override`, {headers: H, data: {chemistry: 'nimh'}})).ok()).toBe(true);
    await openDevice(page, 'WRC2B');
    await expect(page.getByTestId('low-origin')).toHaveText('(leer: eigene Einstellung)');
    await expect(page.getByTestId('low-origin')).toHaveAttribute('data-source', 'override');
});
