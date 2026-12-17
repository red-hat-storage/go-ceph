//go:build ceph_preview && ibm_ceph_group_mirror

// +ceph:api:skip

package rbd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupMirroring(t *testing.T) {
	mconfig := mirrorConfig()
	if mconfig == "" {
		t.Skip("no mirror config env var set")
	}

	conn := radosConnect(t)
	poolName := GetUUID()
	err := conn.MakePool(poolName)
	require.NoError(t, err)
	defer func() {
		assert.NoError(t, conn.DeletePool(poolName))
		conn.Shutdown()
	}()

	ioctx, err := conn.OpenIOContext(poolName)
	assert.NoError(t, err)
	defer func() {
		ioctx.Destroy()
	}()

	// enable per-image mirroring for this pool
	err = SetMirrorMode(ioctx, MirrorModeImage)
	require.NoError(t, err)

	name := GetUUID()
	options := NewRbdImageOptions()
	assert.NoError(t,
		options.SetUint64(ImageOptionOrder, uint64(testImageOrder)))
	err = CreateImage(ioctx, name, testImageSize, options)
	require.NoError(t, err)

	groupName := "mirrorgroup1"
	err = GroupCreate(ioctx, groupName)
	assert.NoError(t, err)

	err = GroupImageAdd(ioctx, groupName, ioctx, name)
	assert.NoError(t, err)

	token, err := CreateMirrorPeerBootstrapToken(ioctx)
	assert.NoError(t, err)
	assert.GreaterOrEqual(t, len(token), 4)

	conn2 := radosConnectConfig(t, mconfig)
	defer conn2.Shutdown()

	err = conn2.MakePool(poolName)
	require.NoError(t, err)
	defer func() {
		assert.NoError(t, conn2.DeletePool(poolName))
	}()

	ioctx2, err := conn2.OpenIOContext(poolName)
	assert.NoError(t, err)
	defer func() {
		ioctx2.Destroy()
	}()

	err = SetMirrorMode(ioctx2, MirrorModeImage)
	require.NoError(t, err)

	err = ImportMirrorPeerBootstrapToken(
		ioctx2, MirrorPeerDirectionRxTx, token)
	assert.NoError(t, err)

	// enable mirroring
	err = MirrorGroupEnable(ioctx, groupName, ImageMirrorModeSnapshot)
	assert.NoError(t, err)

	waitCounter := 30
	// wait for mirroring to be enabled
	for i := 0; i < waitCounter; i++ {
		resp, _ := GetMirrorGroupInfo(ioctx, groupName)
		if resp.State.String() == "enabled" {
			break
		}
		if i == waitCounter-1 {
			assert.Fail(t, "mirror not enabled")
		}
		time.Sleep(2 * time.Second)
	}

	// verify mirror group status on primary
	for i := 0; i < waitCounter; i++ {
		resp, _ := GetGlobalMirrorGroupStatus(ioctx, groupName)
		localStatus, _ := resp.LocalStatus()
		if localStatus.State.String() == "stopped" {
			break
		}
		if i == waitCounter-1 {
			assert.Fail(t, "group status not primary")
		}
		time.Sleep(2 * time.Second)
	}

	// verify mirror group status on secondary
	for i := 0; i < waitCounter; i++ {
		resp, _ := GetGlobalMirrorGroupStatus(ioctx2, groupName)
		localStatus, _ := resp.LocalStatus()
		if localStatus.State.String() == "replaying" {
			break
		}
		if i == waitCounter-1 {
			assert.Fail(t, "group status not secondary")
		}
		time.Sleep(2 * time.Second)
	}

	// Wait for sometime for sync to happen before moving to tests
	time.Sleep(30 * time.Second)

	t.Run("Relocate", func(t *testing.T) {
		// demote primary and promote secondary mirror group
		err = MirrorGroupDemote(ioctx, groupName)
		assert.NoError(t, err)

		// wait for peer mirror group on primary to be secondary
		for i := 0; i < waitCounter; i++ {
			resp, _ := GetMirrorGroupInfo(ioctx, groupName)
			if !resp.Primary {
				break
			}
			if i == waitCounter-1 {
				assert.Fail(t, "mirror group on secondary site is not demoted")
			}
			time.Sleep(2 * time.Second)
		}

		// wait for images to be synced, i.e, wait for up+unkown state on both the clusters
		for i := 0; i < waitCounter; i++ {
			resp1, err := GetGlobalMirrorGroupStatus(ioctx, groupName)
			var localStatus1 SiteMirrorGroupStatus
			if err == nil {
				localStatus1, _ = resp1.LocalStatus()
			}
			if localStatus1.State.String() == "unknown" {
				break
			}
			if i == waitCounter-1 {
				assert.Fail(t, "mirror group on new secondary site is not yet synced")
			}
			time.Sleep(2 * time.Second)
		}

		// wait for images to be synced, i.e, wait for up+unkown state on both the clusters
		for i := 0; i < waitCounter; i++ {
			resp2, err := GetGlobalMirrorGroupStatus(ioctx2, groupName)
			var localStatus2 SiteMirrorGroupStatus
			if err == nil {
				localStatus2, _ = resp2.LocalStatus()
			}
			if localStatus2.State.String() == "unknown" {
				break
			}
			if i == waitCounter-1 {
				assert.Fail(t, "mirror group on old secondary site has not completed syncing")
			}
			time.Sleep(2 * time.Second)
		}

		// promote mirror group
		err = MirrorGroupPromote(ioctx2, groupName, false)
		assert.NoError(t, err)

		// wait for mirror group to be promoted
		for i := 0; i < waitCounter; i++ {
			resp, _ := GetMirrorGroupInfo(ioctx2, groupName)
			if resp.Primary {
				break
			}
			if i == waitCounter-1 {
				assert.Fail(t, "mirror group on new Primary site is not promoted")
			}
			time.Sleep(2 * time.Second)
		}

		// verify mirror group status on primary
		for i := 0; i < waitCounter; i++ {
			resp, _ := GetGlobalMirrorGroupStatus(ioctx2, groupName)
			localStatus, _ := resp.LocalStatus()
			if localStatus.State.String() == "stopped" {
				break
			}
			if i == waitCounter-1 {
				assert.Fail(t, "group status not primary")
			}
			time.Sleep(2 * time.Second)
		}

		// verify mirror group status on secondary
		for i := 0; i < waitCounter; i++ {
			resp, _ := GetGlobalMirrorGroupStatus(ioctx, groupName)
			localStatus, _ := resp.LocalStatus()
			if localStatus.State.String() == "replaying" {
				break
			}
			if i == waitCounter-1 {
				assert.Fail(t, "group status not secondary")
			}
			time.Sleep(2 * time.Second)
		}

		// Wait for sometime for sync to happen before moving to tests
		time.Sleep(10 * time.Second)
	})

	t.Run("GroupImagesAddAndRemoval", func(t *testing.T) {
		// create another image
		name1 := GetUUID()
		options := NewRbdImageOptions()
		assert.NoError(t,
			options.SetUint64(ImageOptionOrder, uint64(testImageOrder)))
		err = CreateImage(ioctx2, name1, testImageSize, options)
		require.NoError(t, err)

		// adding image to mirror enabled group, requires enabling mirroring on image first
		img1, err := OpenImage(ioctx2, name1, NoSnapshot)
		assert.NoError(t, err)
		defer func() {
			assert.NoError(t, img1.Close())
		}()

		err = img1.MirrorEnable(ImageMirrorModeSnapshot)
		assert.NoError(t, err)
		// wait for mirroring to be enabled
		for i := 0; i < waitCounter; i++ {
			resp, _ := img1.GetMirrorImageInfo()
			if resp.State.String() == "enabled" {
				break
			}
			if i == waitCounter-1 {
				assert.Fail(t, "mirror not enabled")
			}
			time.Sleep(2 * time.Second)
		}
		err = GroupImageAdd(ioctx2, groupName, ioctx2, name1)
		assert.NoError(t, err)

		// Wait for membership change to sync to secondary
		for i := 0; i < waitCounter; i++ {
			resp, _ := GetGlobalMirrorGroupStatus(ioctx, groupName)
			localStatus, _ := resp.LocalStatus()
			if localStatus.MirrorImageCount == 2 {
				break
			}
			if i == waitCounter-1 {
				assert.Fail(t, "new image not synced")
			}
			time.Sleep(2 * time.Second)
		}

		// removing image from mirror enabled group should pass
		err = GroupImageRemove(ioctx2, groupName, ioctx2, name1)
		assert.NoError(t, err)

		// image removed from group should still have mirroring enabled
		resp, err := img1.GetMirrorImageInfo()
		assert.Equal(t, "enabled", resp.State.String())

		// Wait for membership change to sync to secondary
		for i := 0; i < waitCounter; i++ {
			resp, _ := GetGlobalMirrorGroupStatus(ioctx, groupName)
			localStatus, _ := resp.LocalStatus()
			if localStatus.MirrorImageCount == 1 {
				break
			}
			if i == waitCounter-1 {
				assert.Fail(t, "removed image not synced")
			}
			time.Sleep(2 * time.Second)
		}

		// disable mirroring on removed image
		err = img1.MirrorDisable(false)
		// if disable fails, verify the error is expected and wait for mirroring to be disabled
		if err != nil && assert.ErrorIs(t, err, ErrBusy) {
			for i := 0; i < waitCounter; i++ {
				err = img1.MirrorDisable(false)
				if err == nil {
					break
				}
				if i == waitCounter-1 {
					assert.Fail(t, "mirror not disabled")
				}
				time.Sleep(2 * time.Second)
			}
		}

		// wait for mirroring to be disabled
		for i := 0; i < waitCounter; i++ {
			resp, _ := img1.GetMirrorImageInfo()
			if resp.State.String() == "disabled" {
				break
			}
			if i == waitCounter-1 {
				assert.Fail(t, "mirror not disabled")
			}
			time.Sleep(2 * time.Second)
		}

		// disable mirroring
		err = MirrorGroupDisable(ioctx2, groupName, false)
		assert.NoError(t, err)
		// wait for mirroring to be disabled
		for i := 0; i < waitCounter; i++ {
			resp, _ := GetMirrorGroupInfo(ioctx2, groupName)
			if resp.State.String() == "disabled" {
				break
			}
			if i == waitCounter-1 {
				assert.Fail(t, "mirror not disabled")
			}
			time.Sleep(2 * time.Second)
		}

		// disable mirroring on group should disable mirroing on the image part of group
		img, err := OpenImage(ioctx2, name, NoSnapshot)
		assert.NoError(t, err)
		defer func() {
			assert.NoError(t, img.Close())
		}()
		resp, err = img.GetMirrorImageInfo()
		assert.Equal(t, "disabled", resp.State.String())

		// enable mirroring
		err = MirrorGroupEnable(ioctx2, groupName, ImageMirrorModeSnapshot)
		assert.NoError(t, err)
		// wait for mirroring to be enabled
		for i := 0; i < waitCounter; i++ {
			resp, _ := GetMirrorGroupInfo(ioctx2, groupName)
			if resp.State.String() == "enabled" {
				break
			}
			if i == waitCounter-1 {
				assert.Fail(t, "mirror not enabled")
			}
			time.Sleep(2 * time.Second)
		}

		// enabling mirroring on group should enable mirroring on the image part of group
		resp, err = img.GetMirrorImageInfo()
		assert.Equal(t, "enabled", resp.State.String())
	})
}
