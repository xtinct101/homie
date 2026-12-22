'use strict';

// Normalize pasted and selected images locally. Canvas strips metadata and
// limits the size of camera photos before anything leaves the browser.
async function prepareImage(file) {
  if (!/^image\/(png|jpe?g|webp|gif|avif|heic|heif)$/i.test(file.type))
    throw Error('Choose a photo or screenshot, such as a PNG or JPEG.');
  if (file.size > 20 * 1024 * 1024) throw Error('Choose an image under 20 MiB.');
  const img = new Image();
  img.src = await new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result);
    reader.onerror = () => reject(Error('Could not read the image.'));
    reader.readAsDataURL(file);
  });
  try { await img.decode(); }
  catch { throw Error('Cannot open this image. Try a PNG or JPEG.'); }
  const canvas = document.createElement('canvas');
  const scale = Math.min(1, 2048 / Math.max(img.naturalWidth, img.naturalHeight));
  canvas.width = Math.max(1, Math.round(img.naturalWidth * scale));
  canvas.height = Math.max(1, Math.round(img.naturalHeight * scale));
  const ctx = canvas.getContext('2d');
  ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
  const fits = url => url.startsWith('data:image/') && url.length <= 4 * Math.floor(2 * 1024 * 1024 / 3);
  if (file.type === 'image/png') {
    const png = canvas.toDataURL('image/png');
    if (fits(png)) return png;
  }
  ctx.globalCompositeOperation = 'destination-over';
  ctx.fillStyle = '#fff';
  ctx.fillRect(0, 0, canvas.width, canvas.height);
  for (const quality of [0.9, 0.75, 0.55]) {
    const jpeg = canvas.toDataURL('image/jpeg', quality);
    if (fits(jpeg)) return jpeg;
  }
  throw Error('This image is too large. Try a smaller screenshot.');
}

function chatThumbnail(src, number) {
  const label = 'Image ' + number;
  return h('button', {
    type: 'button', class: 'chat-thumbnail', 'aria-label': 'View image ' + number,
    onclick: () => sheet((box, close) => {
      box.classList.add('image-viewer');
      box.append(h('div', { class:'spread' }, h('h2', {}, label), iconButton('close', 'Close image', close)),
        h('img', { src, alt:label }));
    }),
  }, h('img', { src, alt:label, loading:'lazy' }));
}

function chatImages(input, composer, currentID, sync, isSending) {
  const drafts = new Map();
  const files = h('input', {type:'file', accept:'image/*', multiple:true, hidden:true, 'aria-label':'Choose images'});
  const tray = h('div', {class:'chat-images', hidden:true, 'aria-label':'Attached images'});
  const list = () => drafts.get(currentID()) || [];
  const choose = () => files.click();
  const attach = iconButton('paperclip', 'Attach images', choose);
  composer.querySelector('.prompt').append(attach);
  composer.prepend(files, tray);
  function render() {
    const items = list();
    tray.hidden = !items.length;
    attach.disabled = items.length >= 4;
    set(tray, ...items.map((item, i) =>
      h('div', {class:'chat-photo'},
        item.src ? chatThumbnail(item.src, i+1) : h('span', {class:'spin', 'aria-label':'Preparing image'}),
        iconButton('close', 'Remove image ' + (i+1), () => {
          items.splice(i, 1);
          if (!items.length) drafts.delete(currentID());
          render();
          input.focus();
        }))));
    sync();
  }
  async function add(selected) {
    if (!selected.length) return;
    if (isSending()) return toast('Wait for the current message to send before attaching another image.');
    const id = currentID(), items = list();
    if (items.length + selected.length > 4) return toast('Attach up to four images per message.');
    const pending = Array.from(selected, file => ({file}));
    items.push(...pending);
    drafts.set(id,items);
    render();
    input.focus();
    for (const item of pending) {
      if (!items.includes(item)) continue;
      try { item.src = await prepareImage(item.file); }
      catch (err) { if (items.includes(item)) { items.splice(items.indexOf(item),1); toast(err.message); } }
      delete item.file;
      if (id === currentID()) render();
    }
  }
  files.onchange = () => { add(files.files); files.value = ''; };
  input.onpaste = e => {
    const images = Array.from(e.clipboardData?.files || []).filter(f => f.type.startsWith('image/'));
    if (images.length) { e.preventDefault(); add(images); }
  };
  composer.ondragover = e => {
    if (!Array.from(e.dataTransfer.types).includes('Files')) return;
    e.preventDefault();
    composer.classList.add('dragging');
  };
  composer.ondragleave = e => { if (!composer.contains(e.relatedTarget)) composer.classList.remove('dragging'); };
  composer.ondrop = e => {
    composer.classList.remove('dragging');
    if (e.dataTransfer.files.length) { e.preventDefault(); add(e.dataTransfer.files); }
  };
  return {
    list, render, choose,
    has(id) { return !!drafts.get(id)?.length; },
    remove(id) { drafts.delete(id); },
    sent(id, sent, nextID) {
      const left = (drafts.get(id) || []).filter(item => !sent.includes(item));
      drafts.delete(id);
      if (left.length) drafts.set(nextID || id, left);
      if (currentID() === id) render();
    },
  };
}
