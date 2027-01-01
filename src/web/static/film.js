"use strict";
// Pictures for videos. The box can't read video, but a browser can. So the first
// device that shows a video draws one moment of it, and the box keeps that for
// all the others. Only what is on the screen is done, two at a time.
const filmWait = [], noFilm = new Set();
let filming = 0;

function isBlack(canvas) {
  const few = el("canvas", { width: 16, height: 16 }), to = few.getContext("2d");
  to.drawImage(canvas, 0, 0, 16, 16);
  return to.getImageData(0, 0, 16, 16).data.every((v, n) => n % 4 === 3 || v < 12);
}

// momentOf draws one moment of a video on a canvas.
function momentOf(address) {
  return new Promise((done, fail) => {
    const film = el("video", { muted: true, playsInline: true, preload: "auto" });
    const end = (error, canvas) => {
      clearTimeout(late);
      film.onerror = film.onloadeddata = film.onseeked = null;
      film.removeAttribute("src");
      film.load(); // stops the download
      if (error) fail(error); else done(canvas);
    };
    const late = setTimeout(() => end(new Error("this video takes too long")), 30000);
    film.onerror = () => end(new Error("this browser doesn't know this kind of video"));
    film.onloadeddata = () => {
      film.onloadeddata = null;
      if (!film.videoWidth) return end(new Error("there is only sound in it"));
      // The very first moment is often black.
      film.currentTime = Math.min(2, (Number.isFinite(film.duration) ? film.duration : 0) / 4);
    };
    film.onseeked = async () => {
      film.onseeked = null;
      const size = Math.min(1, 480 / Math.min(film.videoWidth, film.videoHeight));
      const canvas = el("canvas", { width: Math.round(film.videoWidth * size), height: Math.round(film.videoHeight * size) });
      // Phones often say they are there before the picture is. Playing on for a
      // moment, without sound, helps then.
      for (let n = 0; n < 12 && film.onerror; n++) {
        canvas.getContext("2d").drawImage(film, 0, 0, canvas.width, canvas.height);
        if (!isBlack(canvas)) return end(null, canvas);
        if (n === 2) film.play().catch(() => {});
        await new Promise((next) => setTimeout(next, 250));
      }
      if (film.onerror) end(new Error("there is only black in it"));
    };
    film.src = address;
  });
}

function nextFilm() {
  while (filming < 2 && filmWait.length) {
    const { button, address, id, show } = filmWait.pop(); // the newest is what someone looks at now
    if (!button.isConnected || noFilm.has(address)) continue;
    filming++;
    momentOf(address).then((canvas) => {
      show(canvas);
      if (id) canvas.toBlob((picture) => picture && fetch("/api/library/picture?id=" + encodeURIComponent(id), { method: "POST", body: picture }).catch(() => {}), "image/jpeg", 0.85);
    }).catch(() => noFilm.add(address)).finally(() => { filming--; nextFilm(); });
  }
}

const filmSeen = new IntersectionObserver((seen) => {
  for (const s of seen) {
    if (!s.isIntersecting) continue;
    filmSeen.unobserve(s.target);
    if (s.target.film) filmWait.push(s.target.film);
    s.target.film = null;
  }
  nextFilm();
}, { rootMargin: "100px" });

// filmTile puts a picture on a video's tile. Small is where the box may have
// one, or "". With an id, a new picture is kept there.
function filmTile(button, name, small, address, id) {
  const plain = () => button.replaceChildren(icon("video"), el("span", { textContent: name }));
  const show = (picture) => button.replaceChildren(picture, el("span", { className: "film" }, icon("watch")));
  const make = () => {
    plain();
    button.film = { button, address, id, show };
    filmSeen.observe(button);
  };
  if (!small) return make();
  const image = el("img", { loading: "lazy", alt: name, src: small });
  image.onerror = make;
  show(image);
}
