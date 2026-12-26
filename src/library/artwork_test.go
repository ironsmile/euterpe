package library

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"path"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ironsmile/euterpe/src/art"
	"github.com/ironsmile/euterpe/src/art/artfakes"
	"github.com/ironsmile/euterpe/src/assert"
	"github.com/ironsmile/euterpe/src/config"
	"github.com/ironsmile/euterpe/src/scaler/scalerfakes"
	"golang.org/x/image/draw"
)

// TestFindAndSaveAlbumArtwork checks that album artwork is stored and then searches
// by the following mechanism:
//
//   - First try the database
//   - Then the file system
//   - Finally make an request with the art.Finder
func TestFindAndSaveAlbumArtwork(t *testing.T) {
	bigImage, err := getGreenPNG(400, 400)
	assert.NilErr(t, err, "could not encode big image")

	secondBigImage, err := getGreenPNG(500, 500)
	assert.NilErr(t, err, "could not encode second big image")

	smallImage, err := getGreenPNG(150, 150)
	assert.NilErr(t, err, "could not encode small image")

	var (
		ctx       = t.Context()
		mediaFile = MockMedia{
			artist: "Testy Testov",
			album:  "The Test Strikes Back",
			title:  "One Final Bug",
			track:  1,
			length: 334,
		}
	)

	testCfg := config.GetDefault()
	lib, err := NewLocalLibrary(ctx, testCfg, SQLiteMemoryFile, getTestMigrationFiles())
	if err != nil {
		t.Fatal(err.Error())
	}

	if err := lib.Initialize(); err != nil {
		t.Fatalf("Initializing library: %s", err)
	}

	defer func() { _ = lib.Truncate() }()

	fakeAF := &artfakes.FakeFinder{
		GetFrontImageStub: func(
			_ context.Context,
			artist string,
			album string,
		) ([]byte, error) {
			if artist != mediaFile.artist || album != mediaFile.album {
				return nil, art.ErrImageNotFound
			}

			retSlice := make([]byte, len(bigImage))
			copy(retSlice, bigImage)

			return retSlice, nil
		},
	}
	lib.SetArtFinder(fakeAF)

	fakeScaler := &scalerfakes.FakeScaler{
		ScaleStub: func(ctx context.Context, r io.Reader, toWidth int) ([]byte, error) {
			if toWidth != 60 {
				return nil, fmt.Errorf("expected to scale to size 60")
			}

			inputBytes, err := io.ReadAll(r)
			if err != nil {
				return nil, fmt.Errorf("reading input image: %s", err)
			}

			if len(inputBytes) < 1 {
				return nil, fmt.Errorf("input image is empty")
			}

			if !bytes.Equal(bigImage, inputBytes) &&
				!bytes.Equal(secondBigImage, inputBytes) {
				return nil, fmt.Errorf(
					"expected to resize one of the big images but it was `%s`",
					inputBytes,
				)
			}

			imgb := make([]byte, len(smallImage))
			copy(imgb, smallImage)
			return imgb, nil
		},
	}
	lib.SetScaler(fakeScaler)

	const (
		mediaFilePath   = "path/to/albums/1/first.mp3"
		secondFilePath  = "path/to/albums/2/second.mp3"
		thirdFilePath   = "path/to/albums/3/third.mp3"
		fourthFilePath  = "path/to/albums/4/fourth.mp3"
		thirdAlbumCover = "expected-cover-file-contents"
	)
	mapfs := fstest.MapFS{
		mediaFilePath: &fstest.MapFile{
			Data:    []byte("some-file"),
			ModTime: time.Now(),
		},
		thirdFilePath: &fstest.MapFile{
			Data:    []byte("third-file"),
			ModTime: time.Now(),
		},
		fourthFilePath: &fstest.MapFile{
			Data:    []byte("fourth-file"),
			ModTime: time.Now(),
		},
		"path/to/albums/3/inner/cover.png": &fstest.MapFile{
			Data:    []byte("inner/cover.png"),
			ModTime: time.Now(),
		},
		"path/to/albums/3/.cover.png": &fstest.MapFile{
			Data:    []byte(".cover.png"),
			ModTime: time.Now(),
		},
		"path/to/albums/3/cover-me-baby.jpeg": &fstest.MapFile{
			Data:    []byte("cover-me-baby.jpeg"),
			ModTime: time.Now(),
		},
		"path/to/albums/3/some-artwork-here.jpg": &fstest.MapFile{
			Data:    []byte("some-artwork-here.jpg"),
			ModTime: time.Now(),
		},
		"path/to/albums/3/cover.png": &fstest.MapFile{
			Data:    []byte(thirdAlbumCover),
			ModTime: time.Now(),
		},
	}

	lib.fs = mapfs

	mediaFileInfo := fileInfo{
		Size:     2473221,
		FilePath: mediaFilePath,
		Modified: time.Now(),
	}
	if err := lib.insertMediaIntoDatabase(&mediaFile, mediaFileInfo); err != nil {
		t.Fatalf("inserting media file failed: %s", err)
	}

	firstAlbumID, err := lib.GetAlbumID(mediaFile.album, path.Dir(mediaFilePath))
	if err != nil {
		t.Errorf("error getting first albumID: %s", err)
	}

	// Set-up finished. Actual tests start here. First try to find an image for
	// an album which does not have one in the database.
	assertAlbumImage(t, lib, firstAlbumID, SmallImage, smallImage)

	// Now search for the original image. It should have been stored in the database
	// as part of creating the small one.
	assertAlbumImage(t, lib, firstAlbumID, OriginalImage, bigImage)

	// Search for an image for album which is not in the database at all.
	_, err = lib.FindAndSaveAlbumArtwork(ctx, 42, OriginalImage)
	if !errors.Is(err, ErrAlbumNotFound) {
		t.Errorf("expected error `%+v` but got `%+v`", ErrAlbumNotFound, err)
	}

	// Now, create a new album and store an image for it. Then try to get it from the
	// library right away.
	secondFile := MockMedia{
		artist: "Unit Runner",
		album:  "The Test Strikes Back",
		title:  "Good Coverage",
		track:  2,
		length: 621,
	}
	secondFileInfo := fileInfo{
		Size:     432237211,
		FilePath: secondFilePath,
		Modified: time.Now(),
	}
	if err := lib.insertMediaIntoDatabase(&secondFile, secondFileInfo); err != nil {
		t.Fatalf("inserting second media file failed: %s", err)
	}

	secondAlbumID, err := lib.GetAlbumID(secondFile.album, path.Dir(secondFilePath))
	if err != nil {
		t.Errorf("error getting second albumID: %s", err)
	}

	err = lib.SaveAlbumArtwork(ctx, secondAlbumID, bytes.NewReader(secondBigImage))
	if err != nil {
		t.Fatalf("error saving an album image: %s", err)
	}
	assertAlbumImage(t, lib, secondAlbumID, OriginalImage, secondBigImage)

	// Now get the small version of this original image. This tests converting
	// a big original in the database into the desired size when this size was
	// not found.
	assertAlbumImage(t, lib, secondAlbumID, SmallImage, smallImage)

	// Try finding an image on the file system. Making sure to create a new album
	// before that.
	thirdFile := MockMedia{
		artist: "Unit Runner",
		album:  "Into The New Regressions We Go",
		title:  "Forever More",
		track:  3,
		length: 112,
	}
	thirdFileInfo := fileInfo{
		Size:     23717,
		FilePath: thirdFilePath,
		Modified: time.Now(),
	}
	if err := lib.insertMediaIntoDatabase(&thirdFile, thirdFileInfo); err != nil {
		t.Fatalf("inserting third media file failed: %s", err)
	}

	thirdAlbumID, err := lib.GetAlbumID(thirdFile.album, path.Dir(thirdFilePath))
	if err != nil {
		t.Errorf("error getting third albumID: %s", err)
	}

	assertAlbumImage(t, lib, thirdAlbumID, OriginalImage, []byte(thirdAlbumCover))

	// And now, remove an album's image from the database and make sure it is
	// deleted.
	if err = lib.RemoveAlbumArtwork(ctx, secondAlbumID); err != nil {
		t.Fatalf("error removing artist image: %s", err)
	}

	_, err = lib.FindAndSaveAlbumArtwork(ctx, secondAlbumID, OriginalImage)
	if !errors.Is(err, ErrArtworkNotFound) {
		t.Fatalf("expected artwork not found error but got `%+v`", err)
	}

	// Make sure not found errors are cached and only one request is made to
	// the art finder in case it returns "not found".
	notFoundAF := &artfakes.FakeFinder{
		GetFrontImageStub: func(
			_ context.Context,
			artist string,
			album string,
		) ([]byte, error) {
			return nil, art.ErrImageNotFound
		},
	}
	lib.SetArtFinder(notFoundAF)

	fourthFile := MockMedia{
		artist: "I Have No Funny Ideas At This Point",
		album:  "Fourth Album",
		title:  "Maybe Next Time",
		track:  4,
		length: 113,
	}
	fourthFileInfo := fileInfo{
		Size:     23123542,
		FilePath: fourthFilePath,
		Modified: time.Now(),
	}
	if err := lib.insertMediaIntoDatabase(&fourthFile, fourthFileInfo); err != nil {
		t.Fatalf("inserting fourth media file failed: %s", err)
	}

	fourthAlbumID, err := lib.GetAlbumID(fourthFile.album, path.Dir(fourthFilePath))
	if err != nil {
		t.Errorf("error getting fourth albumID: %s", err)
	}

	for i := 0; i < 10; i++ {
		_, err := lib.FindAndSaveAlbumArtwork(ctx, fourthAlbumID, OriginalImage)
		if !errors.Is(err, ErrArtworkNotFound) {
			t.Fatalf(
				"expected artwork not found error but got `%+v`",
				err,
			)
		}
	}

	if notFoundAF.GetFrontImageCallCount() != 1 {
		t.Error("expected artFinder.GetFrontImageCallCount to have been called only once")
	}
}

// TestSaveArtworkLimits asserts that the SaveAlbumArtwork and SaveArtistImage methods
// enforce the size limits for uploading album artworks and artist images.
func TestSaveArtworkLimits(t *testing.T) {
	ctx := t.Context()
	testCfg := config.GetDefault()
	testCfg.MaxArtworkUploadSize = 10 * 1024
	testCfg.MaxArtworkPixels = 200 * 200
	lib, err := NewLocalLibrary(ctx, testCfg, SQLiteMemoryFile, getTestMigrationFiles())
	if err != nil {
		t.Fatal(err.Error())
	}

	if err := lib.Initialize(); err != nil {
		t.Fatalf("Initializing library: %s", err)
	}

	defer func() { _ = lib.Truncate() }()

	// artwork is bigger than the limit for artwork file size.
	var artwork bytes.Buffer
	artwork.WriteString(strings.Repeat("1234567890", 5*1024))

	err = lib.SaveAlbumArtwork(ctx, 12, &artwork)
	if !errors.Is(err, ErrArtworkTooBig) {
		t.Logf("SaveAlbumArtwork error: %s", err)
		t.Errorf("album artwork file size limit not enforced")
	}

	err = lib.SaveArtistImage(ctx, 12, &artwork)
	if !errors.Is(err, ErrArtworkTooBig) {
		t.Logf("SaveArtistImage error: %s", err)
		t.Errorf("artist image file size limit not enforced")
	}

	// dst is configured to have more pixels than allowed by the library configuration.
	dst := getGreenImage(400, 400)

	artwork.Reset()
	err = png.Encode(&artwork, dst)
	assert.NilErr(t, err, "failed to encode testing artwork PNG")

	err = lib.SaveAlbumArtwork(ctx, 16, &artwork)
	if !errors.Is(err, ErrArtworkTooBig) {
		t.Logf("SaveAlbumArtwork error: %s", err)
		t.Errorf("album artwork file pixels limit not enforced")
	}

	artwork.Reset()
	err = png.Encode(&artwork, dst)
	assert.NilErr(t, err, "failed to encode testing artwork PNG")

	err = lib.SaveArtistImage(ctx, 16, &artwork)
	if !errors.Is(err, ErrArtworkTooBig) {
		t.Logf("SaveArtistImage error: %s", err)
		t.Errorf("artist image file pixels limit not enforced")
	}
}

func assertAlbumImage(
	t *testing.T,
	lib *LocalLibrary,
	albumID int64,
	size ImageSize,
	expectedImage []byte,
) {
	t.Helper()
	ctx := t.Context()

	foundImg, err := lib.FindAndSaveAlbumArtwork(ctx, albumID, size)
	if err != nil {
		t.Fatalf("error finding album image: %s", err)
	}

	foundImgBytes, err := io.ReadAll(foundImg)
	if err != nil {
		t.Fatalf("error reading image reader: %s", err)
	}

	if !bytes.Equal(expectedImage, foundImgBytes) {
		t.Errorf("expected image `%s` but got `%s`", expectedImage, foundImgBytes)
	}
}

func getGreenImage(width, height int) image.Image {
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	green := image.NewUniform(color.RGBA{0x00, 0x1f, 0x00, 0xff})
	draw.Copy(dst, image.Point{}, green, dst.Bounds(), draw.Src, nil)

	return dst
}

func getGreenPNG(width, height int) ([]byte, error) {
	var buff bytes.Buffer
	img := getGreenImage(width, height)
	if err := png.Encode(&buff, img); err != nil {
		return nil, err
	}

	return buff.Bytes(), nil
}
