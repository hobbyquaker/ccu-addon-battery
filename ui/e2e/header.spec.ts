import {expect, test} from '@playwright/test';

// The bar on top is the kit's Header, as in Logic and homematic-manager: the name, the places as
// tabs as tall as the bar (36 px), the version at the right. A place chosen in the bar opens its
// list, also from a device's detail; on a phone the tabs take a second line and nothing scrolls
// sideways.

test('the kit Header: places, the version, back from a detail', async ({page}, info) => {
    await page.goto('./');
    const header = page.getByTestId('header');
    await expect(header.getByRole('heading', {name: 'Batterie'})).toBeVisible();
    await expect(header.getByTestId('version')).toHaveText(/^Version /);
    const tabs = header.getByRole('tab');
    await expect(tabs).toHaveText(['Geräte', 'Eingang', 'Batterien', 'Einkauf', 'Statistik']);
    const box = (await tabs.first().boundingBox())!;
    expect(box.height).toBeGreaterThanOrEqual(34);

    await header.getByRole('tab', {name: 'Statistik'}).click();
    await expect(header.getByRole('tab', {name: 'Statistik'})).toHaveAttribute('aria-selected', 'true');

    await header.getByRole('tab', {name: 'Geräte'}).click();
    await page.getByRole('button', {name: 'WRC2A', exact: true}).click();
    await expect(page.getByTestId('device-detail')).toBeVisible();
    // the open place chosen again: back to its list
    await header.getByRole('tab', {name: 'Geräte'}).click();
    await expect(page.getByTestId('device-detail')).toHaveCount(0);
    await expect(page.getByRole('button', {name: 'WRC2A', exact: true})).toBeVisible();

    if (info.project.name === 'phone') {
        // two lines: the name above the tabs
        const title = (await header.getByRole('heading').boundingBox())!;
        expect((await tabs.first().boundingBox())!.y).toBeGreaterThan(title.y + title.height - 1);
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
});
