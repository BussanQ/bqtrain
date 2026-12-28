const assert = require('node:assert/strict')
module.exports = async function (page, state) {
  const panel = page.locator('.floating-monitor')
  const headers = {
    'access-control-allow-origin': 'http://localhost:34115',
    'access-control-allow-headers': '*',
    'access-control-allow-methods': 'GET,POST',
  }
  const system = '**/api/system',
    details = '**/api/system/live',
    unload = '**/api/inference/unload'
  let last = 0,
    model = true,
    unloaded,
    instance = 'first',
    other = true
  await page.route(system, (route) =>
    route.fulfill({
      headers,
      json: {
        sampled_at: Date.now(),
        last_api_at: last,
        cpu: { usage_percent: 42 },
        memory: { total_gb: 32, used_gb: 16, percent_used: 50 },
        gpu: {
          devices: [
            {
              index: 0,
              name: 'Mock device',
              temperature_c: 50,
              power_draw_w: 20,
              gpu_utilization_pct: 37,
              vram_total_gb: 20,
              vram_used_gb: 5,
            },
          ],
        },
      },
    })
  )
  await page.route(details, (route) =>
    route.fulfill({
      headers,
      json: {
        sampled_at: Date.now(),
        other_models_in_use: other,
        models: model
          ? [
              {
                instance,
                id: 'mock',
                name: '模拟模型',
                engine: 'fake',
                pid: 888,
                active: 0,
                estimated: 1073741824,
              },
            ]
          : [],
        process: {
          processes: [
            { pid: 888, rss_bytes: 536870912 },
            { pid: 3, rss_bytes: 67108864 },
          ],
        },
      },
    })
  )
  await page.route(unload, (route) => {
    if (route.request().method() === 'OPTIONS') return route.fulfill({ headers, status: 204 })
    unloaded = route.request().postDataJSON()
    if (instance === 'second') instance = 'third'
    else {
      model = false
      other = false
    }
    return route.fulfill({ headers, json: { status: 'unloaded' } })
  })
  const control = page.locator('.settings')
  await control.getByLabel('使用华氏温度').check()
  await control.getByLabel('时钟格式').selectOption('12')
  await control.getByLabel('显示时区').selectOption('UTC')
  await control.getByLabel('监控刷新间隔').selectOption('1')
  await control.getByLabel('自定义图表范围').fill('7')
  await control.getByLabel('收到推理 API 请求时自动显示监控').check()
  assert.equal(await panel.count(), 0)
  last = Date.now()
  await panel.getByText('122.0 °F', { exact: true }).waitFor()
  const handle = panel.locator('header b')
  await handle.hover()
  const pos = await handle.boundingBox()
  assert.ok(
    await page.evaluate(
      ({ x, y }) => !!document.elementFromPoint(x + 10, y + 6)?.closest('.floating-monitor header'),
      pos
    )
  )
  await page.mouse.move(pos.x + 10, pos.y + 6)
  await page.mouse.down()
  await page.mouse.move(185, 70, { steps: 6 })
  await page.mouse.up()
  const moved = await panel.boundingBox()
  assert.ok(moved.x < 250)
  await handle.focus()
  await handle.press('Shift+ArrowRight')
  assert.equal((await panel.boundingBox()).x, moved.x + 20)
  const resize = panel.getByLabel('调整悬浮监控大小')
  await resize.press('Shift+ArrowRight')
  assert.equal((await panel.boundingBox()).width, moved.width + 20)
  const edge = await resize.boundingBox()
  await page.mouse.move(edge.x + 5, edge.y + 5)
  await page.mouse.down()
  await page.mouse.move(edge.x + 46, edge.y + 12, { steps: 3 })
  await page.mouse.up()
  assert.ok((await panel.boundingBox()).width > moved.width + 39)
  await handle.press('Home')
  await page.waitForFunction(
    (width) => document.querySelector('.floating-monitor')?.getBoundingClientRect().width === width,
    moved.width
  )
  await handle.press('Shift+ArrowLeft')
  await handle.press('Shift+ArrowLeft')
  await control.getByLabel('单独列出每个模型进程的内存占用').check()
  await control.getByLabel('显示已加载模型和卸载按钮').check()
  await panel.locator('.resident').getByText('模拟模型').waitFor()
  await panel.locator('.breakdown').getByText('512 MiB').waitFor()
  await panel.getByText('其他账户的模型正在占用内存。').waitFor()
  await panel.getByTitle('打开模型对话').waitFor()
  await panel.getByTitle('隐藏到下次加载').click()
  await panel.locator('.resident').waitFor({ state: 'hidden' })
  assert.ok(await control.getByLabel('显示已加载模型和卸载按钮').isChecked())
  instance = 'second'
  await panel.locator('.resident').waitFor()
  await panel.getByTitle('卸载模型').click()
  await page.getByText('模型仍在内存中，请检查是否有新的加载请求。', { exact: true }).waitFor()
  assert.deepEqual(unloaded, { model_path: 'mock', expected_pid: 888, expected_instance: 'second' })
  await panel.getByTitle('卸载模型').click()
  await panel.locator('.resident').waitFor({ state: 'hidden' })
  assert.deepEqual(unloaded, { model_path: 'mock', expected_pid: 888, expected_instance: 'third' })
  await panel.getByTitle('打开系统监控').click()
  await page.getByLabel('图表范围').selectOption('7')
  await page.getByRole('button', { name: '暂停', exact: true }).click()
  await page.getByText('暂停采样', { exact: true }).waitFor()
  await page.getByRole('button', { name: '继续', exact: true }).click()
  await panel.getByTitle('关闭悬浮面板').click()
  await panel.waitFor({ state: 'hidden' })
  await page.locator('.nav-btn[title="设置"]').click()
  await control.getByLabel('收到推理 API 请求时自动显示监控').uncheck()
  await control.getByLabel('显示已加载模型和卸载按钮').uncheck()
  await page.unroute(unload)
  await page.unroute(system)
  await page.unroute(details)
  console.log('Time zone, automatic floating monitor, drag, load card and custom chart interval passed')
}
